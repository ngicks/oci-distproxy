package prune_test

import (
	"bytes"
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

const (
	ubuntu   = "docker.io/library/ubuntu"
	app      = "ghcr.io/owner/app"
	sbomType = "application/vnd.example.sbom.v1"
	// tempSuffix is a name suffix vrootdriver.PutContent gives a temporary
	// file.
	tempSuffix = ".ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp"
)

// layoutCase is an export layout and the name of a pool blob of a digest
// of any algorithm in it.
type layoutCase struct {
	layout   exportlayout.Layout
	blobPath func(dgst string) string
}

var layoutCases = []layoutCase{
	{
		layout:   exportlayout.ModifiedOci,
		blobPath: func(dgst string) string { return "/blobs/" + strings.Replace(dgst, ":", "/", 1) },
	},
	{
		layout:   exportlayout.Flat,
		blobPath: func(dgst string) string { return "/" + strings.Replace(dgst, ":", "_", 1) },
	},
}

func hexOf(dgst string) string {
	_, hex, _ := strings.Cut(dgst, ":")
	return hex
}

func newDriver(t *testing.T, dir string) storagedriver.StorageDriver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}

// startServer serves the store in dir the way the command does. The
// returned function stops the server, which prune requires before it runs.
func startServer(
	t *testing.T,
	dir string,
	layout exportlayout.Layout,
	writeOnce bool,
) (string, func()) {
	t.Helper()

	exp, warnings, err := exportlayout.New(t.Context(), newDriver(t, dir), layout)
	if err != nil {
		t.Fatalf("exportlayout.New: %v", err)
	}

	if len(warnings) > 0 {
		t.Fatalf("exportlayout.New: warnings %v", warnings)
	}

	store := registrylayout.New(exp)
	cfg := server.Config{
		Driver:    exp,
		Index:     store,
		Manifests: store,
		Tags:      store,
		WriteOnce: writeOnce,
	}

	ctx, cancel := context.WithCancel(t.Context())

	running, err := server.Start(ctx, cfg, "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}

	stopped := false
	stop := func() {
		if stopped {
			return
		}

		stopped = true

		cancel()

		if err := running.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
	}

	t.Cleanup(stop)

	return "http://" + running.Addr().String(), stop
}

// fixture is what a clean store holds: a two-platform index and an image
// that share one layer, an artifact whose subject is the index and an image
// pushed by digest only.
type fixture struct {
	index    registrytest.Index
	solo     registrytest.Image
	sbom     registrytest.Image
	byDigest registrytest.Image
}

func pushFixture(t *testing.T, baseUrl string) fixture {
	t.Helper()

	f := fixture{
		index: registrytest.NewIndex(t, "base", "amd64", "arm64"),
		solo:  registrytest.NewPlatformImage(t, "base", "s390x"),
	}
	f.sbom = registrytest.NewArtifactFor(
		t, "sbom", sbomType, registrytest.MediaTypeImageIndex, f.index.Manifest,
	)
	f.byDigest = registrytest.NewImage(t, "by-digest")

	registrytest.PushIndex(t, baseUrl, ubuntu, "24.04", f.index)
	registrytest.Push(t, baseUrl, ubuntu, "solo", f.solo)
	registrytest.PushBlob(t, baseUrl, ubuntu, f.sbom.Config)
	registrytest.PushBlob(t, baseUrl, ubuntu, f.sbom.Layer)
	registrytest.PushManifest(
		t, baseUrl, ubuntu, f.sbom.ManifestDigest,
		registrytest.MediaTypeImageManifest, f.sbom.Manifest,
	)
	registrytest.Push(t, baseUrl, app, f.byDigest.ManifestDigest, f.byDigest)

	return f
}

// startUpload starts a blob upload with POST and sends one chunk with
// PATCH, and never finishes it.
func startUpload(t *testing.T, baseUrl, repo string, chunk []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, baseUrl+"/v2/"+repo+"/blobs/uploads/", nil,
	)
	if err != nil {
		t.Fatalf("new upload request: %v", err)
	}

	resp, body := registrytest.Do(t, req)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST upload: status %d, body %s", resp.StatusCode, body)
	}

	location, err := resp.Location()
	if err != nil {
		t.Fatalf("POST upload: Location: %v", err)
	}

	req, err = http.NewRequestWithContext(
		t.Context(), http.MethodPatch, location.String(), bytes.NewReader(chunk),
	)
	if err != nil {
		t.Fatalf("new patch request: %v", err)
	}

	req.Header.Set("Content-Type", "application/octet-stream")

	resp, body = registrytest.Do(t, req)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("PATCH upload: status %d, body %s", resp.StatusCode, body)
	}
}

func sortedItems(items ...prune.Item) []prune.Item {
	slices.SortFunc(items, func(a, b prune.Item) int { return strings.Compare(a.Path, b.Path) })
	return items
}

func item(path string, content []byte) prune.Item {
	return prune.Item{Path: path, Size: int64(len(content))}
}

// writeFile writes content at the slash-separated path p of the store in
// dir.
func writeFile(t *testing.T, dir, p string, content []byte) {
	t.Helper()

	name := filepath.Join(dir, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(name, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// snapshot returns the content of every file of the store in dir, and an
// empty value for every directory.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		if d.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}

		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		out[filepath.ToSlash(rel)] = string(b)

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}

	return out
}
