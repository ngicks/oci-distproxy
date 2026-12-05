package server_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

func TestServerWriteOnce(t *testing.T) { forEachKind(t, registryKinds, testServerWriteOnce) }

func testServerWriteOnce(t *testing.T, st testStore) {
	const (
		repo      = "docker.io/library/ubuntu"
		otherRepo = "ghcr.io/owner/app"
	)

	baseUrl := startServerWith(t, newWriteOnceConfigOn(st.inner(t)))

	imgA := registrytest.NewImage(t, "write-once-a")
	imgB := registrytest.NewImage(t, "write-once-b")

	t.Run("repeated push writes nothing", func(t *testing.T) {
		// The first push proves that the store sees writes at all.
		if got := st.writes(
			t,
			func() { registrytest.Push(t, baseUrl, repo, "v1", imgA) },
		); len(
			got,
		) == 0 {
			t.Fatal("first push: no store file written")
		}

		assertNoWrites(t, st, func() {
			got := registrytest.Push(t, baseUrl, repo, "v1", imgA)
			if got != imgA.ManifestDigest {
				t.Errorf("second push: Docker-Content-Digest %q, want %q", got, imgA.ManifestDigest)
			}
		})
	})

	t.Run("tag change is rejected", func(t *testing.T) {
		registrytest.PushBlob(t, baseUrl, repo, imgB.Config)
		registrytest.PushBlob(t, baseUrl, repo, imgB.Layer)

		resp, body := putManifest(t, baseUrl, repo, "v1", imgB.Manifest)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("PUT B as v1: status %d, want 409, body %s", resp.StatusCode, body)
		}

		var errs errorsJson
		if err := json.Unmarshal(body, &errs); err != nil || len(errs.Errors) != 1 {
			t.Fatalf("PUT B as v1: error body %s: %v", body, err)
		}

		if e := errs.Errors[0]; e.Code != "DENIED" || !strings.Contains(e.Message, "tag v1 ") ||
			!strings.Contains(e.Message, imgA.ManifestDigest) ||
			!strings.Contains(e.Message, imgB.ManifestDigest) {
			t.Errorf("PUT B as v1: error %+v, want DENIED naming v1 and both digests", e)
		}

		assertTag(t, baseUrl, repo, "v1", imgA.ManifestDigest)

		// The handler rejects before the registry sees the manifest, so B
		// has no revision in the repository. Its blobs were uploaded before
		// and stay.
		if p := revisionLink(repo, imgB.ManifestDigest); st.files(t)[p] != nil {
			t.Errorf("revision link of B %s exists", p)
		}
	})

	t.Run("new tag is accepted", func(t *testing.T) {
		registrytest.Push(t, baseUrl, repo, "v2", imgB)
		assertTag(t, baseUrl, repo, "v2", imgB.ManifestDigest)
	})

	t.Run("second repository links shared blobs", func(t *testing.T) {
		written := st.writes(t, func() { registrytest.Push(t, baseUrl, otherRepo, "v1", imgA) })

		for _, p := range written {
			if strings.HasPrefix(p, "docker/registry/v2/blobs/") {
				t.Errorf("%s written by the push to a second repository", p)
			}
		}

		for _, blob := range [][]byte{imgA.Config, imgA.Layer} {
			if p := layerLink(otherRepo, registrytest.Digest(blob)); !slices.Contains(written, p) {
				t.Errorf("%s not written by the push, written: %v", p, written)
			}
		}
	})

	t.Run("push by digest writes nothing", func(t *testing.T) {
		assertNoWrites(t, st, func() {
			got := registrytest.Push(t, baseUrl, repo, imgA.ManifestDigest, imgA)
			if got != imgA.ManifestDigest {
				t.Errorf("push by digest: Docker-Content-Digest %q, want %q",
					got, imgA.ManifestDigest)
			}
		})
	})

	t.Run("repeated referrer push writes nothing", func(t *testing.T) {
		sbom := registrytest.NewArtifact(t, "write-once-sbom", "application/sbom", imgA)

		push := func(i int) {
			registrytest.PushBlob(t, baseUrl, repo, sbom.Config)
			registrytest.PushBlob(t, baseUrl, repo, sbom.Layer)

			resp, body := putManifest(t, baseUrl, repo, "sbom", sbom.Manifest)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("PUT artifact #%d: status %d, body %s", i, resp.StatusCode, body)
			}

			if got := resp.Header.Get("OCI-Subject"); got != imgA.ManifestDigest {
				t.Errorf("PUT artifact #%d: OCI-Subject %q, want %q", i, got, imgA.ManifestDigest)
			}
		}

		push(0)
		assertNoWrites(t, st, func() { push(1) })

		link := slashPath(
			"docker/registry/v2/repositories", repo, "_referrers",
			"sha256", encoded(imgA.ManifestDigest), "sha256", encoded(sbom.ManifestDigest), "link",
		)
		if _, ok := st.files(t)[link]; !ok {
			t.Errorf("referrer link %s missing", link)
		}
	})

	t.Run("deleting a manifest frees its tag", func(t *testing.T) {
		resp, body := registrytest.DeleteManifest(t, baseUrl, repo, imgA.ManifestDigest)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("DELETE A: status %d, want 202, body %s", resp.StatusCode, body)
		}

		imgC := registrytest.NewImage(t, "write-once-c")
		registrytest.Push(t, baseUrl, repo, "v1", imgC)
		assertTag(t, baseUrl, repo, "v1", imgC.ManifestDigest)
	})
}

// TestServerWriteOnceDriverRejects bypasses the tag check of the handler
// with a resolver that never finds a tag, so the driver alone stops the tag
// change.
func TestServerWriteOnceDriverRejects(t *testing.T) {
	forEachKind(t, registryKinds, testServerWriteOnceDriverRejects)
}

func testServerWriteOnceDriverRejects(t *testing.T, st testStore) {
	const repo = "docker.io/library/ubuntu"

	cfg := newWriteOnceConfigOn(st.inner(t))
	cfg.Tags = missingTags{}
	baseUrl := startServerWith(t, cfg)

	imgA := registrytest.NewImage(t, "driver-rejects-a")
	imgB := registrytest.NewImage(t, "driver-rejects-b")

	registrytest.Push(t, baseUrl, repo, "v1", imgA)
	registrytest.PushBlob(t, baseUrl, repo, imgB.Config)
	registrytest.PushBlob(t, baseUrl, repo, imgB.Layer)

	resp, body := putManifest(t, baseUrl, repo, "v1", imgB.Manifest)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("PUT B as v1: status %d, want 500, body %s", resp.StatusCode, body)
	}

	var errs errorsJson
	if err := json.Unmarshal(body, &errs); err != nil || len(errs.Errors) == 0 ||
		errs.Errors[0].Code != "UNKNOWN" {
		t.Errorf("PUT B as v1: error body %s, want code UNKNOWN", body)
	}

	assertTag(t, baseUrl, repo, "v1", imgA.ManifestDigest)

	// The registry stores the revision and indexes it under the tag before
	// it moves the tag, so both links of B remain.
	files := st.files(t)

	for _, p := range []string{
		revisionLink(repo, imgB.ManifestDigest),
		slashPath(
			"docker/registry/v2/repositories", repo, "_manifests/tags/v1/index/sha256",
			encoded(imgB.ManifestDigest), "link",
		),
	} {
		if _, ok := files[p]; !ok {
			t.Errorf("link of B %s missing, want it to exist", p)
		}
	}
}

func TestNewWriteOnceWithoutTags(t *testing.T) {
	cfg := newConfig(t, t.TempDir())
	cfg.WriteOnce = true

	if _, err := server.New(t.Context(), cfg); err == nil {
		t.Fatal("New: expected an error for WriteOnce without Tags, got nil")
	}
}

func newWriteOnceConfigOn(driver storagedriver.StorageDriver) server.Config {
	store := registrylayout.New(driver)

	return server.Config{
		Driver:    driver,
		Index:     store,
		Manifests: store,
		WriteOnce: true,
		Tags:      store,
	}
}

type missingTags struct{}

func (missingTags) ResolveTag(context.Context, string, string) (digest.Digest, bool, error) {
	return "", false, nil
}

type fileState struct {
	info    fs.FileInfo
	content []byte
}

// snapshot records every regular file under dir by slash-separated relative
// path. Upload directories hold scratch data that write-once leaves alone,
// so they are skipped: _uploads of the registry layout and .uploads of the
// export layouts.
func snapshot(t *testing.T, dir string) map[string]fileState {
	t.Helper()

	out := map[string]fileState{}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			if d.Name() == "_uploads" || d.Name() == ".uploads" {
				return filepath.SkipDir
			}

			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		out[filepath.ToSlash(rel)] = fileState{info: info, content: content}

		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}

	return out
}

func assertTag(t *testing.T, baseUrl, repo, tag, want string) {
	t.Helper()

	resp, body := registrytest.GetManifest(t, baseUrl, repo, tag)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s:%s: status %d, body %s", repo, tag, resp.StatusCode, body)
	}

	if got := resp.Header.Get("Docker-Content-Digest"); got != want {
		t.Errorf("%s:%s resolves to %s, want %s", repo, tag, got, want)
	}
}

func revisionLink(repo, dgst string) string {
	return slashPath(
		"docker/registry/v2/repositories",
		repo,
		"_manifests/revisions/sha256",
		encoded(dgst),
		"link",
	)
}

func layerLink(repo, dgst string) string {
	return slashPath(
		"docker/registry/v2/repositories",
		repo,
		"_layers/sha256",
		encoded(dgst),
		"link",
	)
}

func slashPath(elem ...string) string {
	return strings.Join(elem, "/")
}

// backdate sets the modification time of every file under dir far into the
// past, so that any later rewrite shows up as a changed modification time
// regardless of the clock granularity of the file system.
func backdate(t *testing.T, dir string) {
	t.Helper()

	past := time.Unix(0, 0)

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		return os.Chtimes(p, past, past)
	})
	if err != nil {
		t.Fatalf("backdate %s: %v", dir, err)
	}
}

type errorsJson struct {
	Errors []errorJson `json:"errors"`
}

type errorJson struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
