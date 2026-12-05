package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

const (
	ubuntu      = "docker.io/library/ubuntu"
	app         = "ghcr.io/owner/app"
	sbomType    = "application/vnd.example.sbom.v1"
	ociLayoutV1 = `{"imageLayoutVersion":"1.0.0"}`
	refNameKey  = "org.opencontainers.image.ref.name"
)

// goldenPush is what the golden tests of the layouts and the tests after
// them push.
type goldenPush struct {
	index registrytest.Index
	sbom  registrytest.Image
}

func pushGolden(t *testing.T, baseUrl string) goldenPush {
	t.Helper()

	idx := registrytest.NewIndex(t, "golden", "amd64", "arm64")
	if got := registrytest.PushIndex(t, baseUrl, ubuntu, "24.04", idx); got != idx.ManifestDigest {
		t.Fatalf("push index: Docker-Content-Digest %q, want %q", got, idx.ManifestDigest)
	}

	sbom := registrytest.NewArtifactFor(
		t, "golden-sbom", sbomType, registrytest.MediaTypeImageIndex, idx.Manifest,
	)
	pushArtifact(t, baseUrl, ubuntu, sbom)

	return goldenPush{index: idx, sbom: sbom}
}

// exportCase is an export layout and what the tests need to know of its
// files.
type exportCase struct {
	layout exportlayout.Layout
	// blobFile returns the slash-separated path of the pool blob of a digest
	// of any algorithm in the store.
	blobFile func(dgst string) string
	// keepsEmptiedTags tells whether the tags list of a repository whose
	// last tag was deleted answers 200 with no tags. The other answer is 404,
	// as for a repository that never had a tag. The modified-oci layout
	// keeps the emptied _tag directory, and the flat layout keeps no
	// directory.
	keepsEmptiedTags bool
}

var exportCases = []exportCase{
	{
		layout: exportlayout.ModifiedOci,
		blobFile: func(dgst string) string {
			return "blobs/" + strings.Replace(dgst, ":", "/", 1)
		},
		keepsEmptiedTags: true,
	},
	{
		layout:   exportlayout.Flat,
		blobFile: func(dgst string) string { return strings.Replace(dgst, ":", "_", 1) },
	},
	{
		layout:   flatOverHttp,
		blobFile: func(dgst string) string { return strings.Replace(dgst, ":", "_", 1) },
	},
}

// newExportConfig composes the server on an export layout of dir the way
// the command does.
func newExportConfig(
	t *testing.T,
	dir string,
	layout exportlayout.Layout,
	writeOnce bool,
	opts ...exportlayout.Option,
) server.Config {
	t.Helper()

	if layout == flatOverHttp {
		inner, _ := newStagedStore(t, dir)
		return newExportConfigOn(t, inner, exportlayout.Flat, writeOnce, opts...)
	}

	return newExportConfigOn(t, newDriver(t, dir), layout, writeOnce, opts...)
}

func newExportConfigOn(
	t *testing.T,
	inner storagedriver.StorageDriver,
	layout exportlayout.Layout,
	writeOnce bool,
	opts ...exportlayout.Option,
) server.Config {
	t.Helper()

	exp, warnings, err := exportlayout.New(t.Context(), inner, layout, opts...)
	if err != nil {
		t.Fatalf("exportlayout.New: %v", err)
	}

	if len(warnings) > 0 {
		t.Fatalf("exportlayout.New: warnings %v", warnings)
	}

	store := registrylayout.New(exp)

	return server.Config{
		Driver:    exp,
		Index:     store,
		Manifests: store,
		Tags:      store,
		WriteOnce: writeOnce,
	}
}

func newModociConfig(t *testing.T, dir string, writeOnce bool) server.Config {
	t.Helper()

	return newExportConfig(t, dir, exportlayout.ModifiedOci, writeOnce)
}

// startStoppable starts a server that the returned function stops before
// the test ends.
func startStoppable(t *testing.T, cfg server.Config) (string, func()) {
	t.Helper()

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

func pushArtifact(t *testing.T, baseUrl, repo string, artifact registrytest.Image) {
	t.Helper()

	registrytest.PushBlob(t, baseUrl, repo, artifact.Config)
	registrytest.PushBlob(t, baseUrl, repo, artifact.Layer)
	registrytest.PushManifest(
		t, baseUrl, repo, artifact.ManifestDigest,
		registrytest.MediaTypeImageManifest, artifact.Manifest,
	)
}

// storeFiles returns the content of every file of a store by
// slash-separated path, without the uploads in progress.
func storeFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()

	out := map[string][]byte{}

	for p, state := range snapshot(t, dir) {
		out[p] = state.content
	}

	return out
}

func refIndex(mediaType string, manifest []byte, tag string) string {
	desc := `{"mediaType":"` + mediaType + `","digest":"` + registrytest.Digest(manifest) +
		`","size":` + strconv.Itoa(len(manifest))
	if tag != "" {
		desc += `,"annotations":{"` + refNameKey + `":"` + tag + `"}`
	}

	return `{"schemaVersion":2,"mediaType":"` + registrytest.MediaTypeImageIndex +
		`","manifests":[` + desc + `}]}`
}

func assertSameJson(t *testing.T, name string, got []byte, want string) {
	t.Helper()

	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}

	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s: want: %v", name, err)
	}

	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}

func assertJsonList(t *testing.T, u, key string, want []string) {
	t.Helper()

	resp, body := get(t, u)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d, body %s", u, resp.StatusCode, body)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("GET %s: decode %s: %v", u, body, err)
	}

	var got []string
	if err := json.Unmarshal(fields[key], &got); err != nil {
		t.Fatalf("GET %s: decode %s of %s: %v", u, key, body, err)
	}

	if !slices.Equal(got, want) {
		t.Errorf("GET %s: %s %v, want %v", u, key, got, want)
	}
}

func assertReferrer(t *testing.T, baseUrl string, g goldenPush) {
	t.Helper()

	got := getReferrers(t, baseUrl, ubuntu, g.index.ManifestDigest)
	if len(got) != 1 || got[0].Digest != g.sbom.ManifestDigest ||
		got[0].ArtifactType != sbomType || got[0].Size != int64(len(g.sbom.Manifest)) {
		t.Errorf("referrers of the index: %+v, want the sbom", got)
	}
}
