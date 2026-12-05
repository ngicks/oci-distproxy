package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

func TestServerPushPull(t *testing.T) { forEachKind(t, registryKinds, testServerPushPull) }

func testServerPushPull(t *testing.T, st testStore) {
	baseUrl := startServerWith(t, newConfigOn(st.inner(t)))

	resp, body := get(t, baseUrl+"/v2/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
	}

	repos := []string{"docker.io/library/ubuntu", "ghcr.io/owner/app"}
	img := registrytest.NewImage(t, "server-test")

	for _, repo := range repos {
		pushed := registrytest.Push(t, baseUrl, repo, "latest", img)
		if pushed != img.ManifestDigest {
			t.Errorf("push %s: Docker-Content-Digest %q, want %q", repo, pushed, img.ManifestDigest)
		}
	}

	for _, repo := range repos {
		for _, ref := range []string{"latest", img.ManifestDigest} {
			resp, body := registrytest.GetManifest(t, baseUrl, repo, ref)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET manifest %s@%s: status %d, body %s", repo, ref, resp.StatusCode, body)
			}

			if got := resp.Header.Get("Docker-Content-Digest"); got != img.ManifestDigest {
				t.Errorf(
					"GET manifest %s@%s: Docker-Content-Digest %q, want %q",
					repo,
					ref,
					got,
					img.ManifestDigest,
				)
			}

			if !bytes.Equal(body, img.Manifest) {
				t.Errorf("GET manifest %s@%s: body differs from the pushed manifest", repo, ref)
			}
		}

		for _, blob := range [][]byte{img.Config, img.Layer} {
			resp, body := registrytest.GetBlob(t, baseUrl, repo, registrytest.Digest(blob))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET blob %s: status %d", repo, resp.StatusCode)
			}

			if !bytes.Equal(body, blob) {
				t.Errorf("GET blob %s: body differs from the pushed blob", repo)
			}
		}
	}

	files := slices.Collect(maps.Keys(st.files(t)))

	for _, p := range []string{
		"docker/registry/v2/blobs/",
		"docker/registry/v2/repositories/docker.io/library/ubuntu/_manifests/",
		"docker/registry/v2/repositories/ghcr.io/owner/app/_manifests/",
	} {
		if !slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, p) }) {
			t.Errorf("store layout: no file below %s", p)
		}
	}
}

func TestServerNotFound(t *testing.T) {
	baseUrl := startServer(t, t.TempDir())

	registrytest.Push(
		t,
		baseUrl,
		"docker.io/library/ubuntu",
		"latest",
		registrytest.NewImage(t, "not-found"),
	)

	for _, c := range []struct {
		repo, ref string
	}{
		{"docker.io/library/missing", "latest"},
		{"docker.io/library/ubuntu", "missing"},
		{"docker.io/library/ubuntu", registrytest.Digest([]byte("missing"))},
	} {
		resp, body := registrytest.GetManifest(t, baseUrl, c.repo, c.ref)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf(
				"GET manifest %s:%s: status %d, want 404, body %s",
				c.repo,
				c.ref,
				resp.StatusCode,
				body,
			)
		}
	}
}

func TestServerDelete(t *testing.T) { forEachKind(t, registryKinds, testServerDelete) }

func testServerDelete(t *testing.T, st testStore) {
	baseUrl := startServerWith(t, newConfigOn(st.inner(t)))

	const repo = "docker.io/library/ubuntu"

	img := registrytest.NewImage(t, "delete")
	registrytest.Push(t, baseUrl, repo, "latest", img)

	for _, p := range []string{
		"/v2/" + repo + "/manifests/" + img.ManifestDigest,
		"/v2/" + repo + "/blobs/" + registrytest.Digest(img.Layer),
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, baseUrl+p, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}

		resp, body := registrytest.Do(t, req)
		if resp.StatusCode != http.StatusAccepted {
			t.Errorf("DELETE %s: status %d, want 202, body %s", p, resp.StatusCode, body)
		}

		resp, body = get(t, baseUrl+p)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s after delete: status %d, want 404, body %s", p, resp.StatusCode, body)
		}
	}
}

func TestServerReferrers(t *testing.T) { forEachKind(t, registryKinds, testServerReferrers) }

func testServerReferrers(t *testing.T, st testStore) {
	const (
		repo         = "docker.io/library/ubuntu"
		artifactType = "application/vnd.example.sbom.v1"
	)

	baseUrl := startServerWith(t, newConfigOn(st.inner(t)))

	img := registrytest.NewImage(t, "referrers-subject")
	registrytest.Push(t, baseUrl, repo, "latest", img)

	sbom := registrytest.NewArtifact(t, "sbom", artifactType, img)
	registrytest.PushBlob(t, baseUrl, repo, sbom.Config)
	registrytest.PushBlob(t, baseUrl, repo, sbom.Layer)

	resp, body := putManifest(t, baseUrl, repo, sbom.ManifestDigest, sbom.Manifest)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT artifact: status %d, body %s", resp.StatusCode, body)
	}

	if got := resp.Header.Get("OCI-Subject"); got != img.ManifestDigest {
		t.Errorf("PUT artifact: OCI-Subject %q, want %q", got, img.ManifestDigest)
	}

	got := getReferrers(t, baseUrl, repo, img.ManifestDigest)
	if len(got) != 1 {
		t.Fatalf("referrers: %+v, want one", got)
	}

	want := referrerJson{
		MediaType:    registrytest.MediaTypeImageManifest,
		Digest:       sbom.ManifestDigest,
		Size:         int64(len(sbom.Manifest)),
		ArtifactType: artifactType,
	}
	if got[0].MediaType != want.MediaType || got[0].Digest != want.Digest ||
		got[0].Size != want.Size || got[0].ArtifactType != want.ArtifactType ||
		got[0].Annotations["seed"] != "sbom" {
		t.Errorf("referrer %+v, want %+v with annotation seed=sbom", got[0], want)
	}

	link := slashPath(
		"docker/registry/v2/repositories", repo,
		"_referrers/sha256", encoded(img.ManifestDigest),
		"sha256", encoded(sbom.ManifestDigest), "link",
	)

	files := st.files(t)
	assertBucketHoldsOnlyStore(t, st)

	for p := range files {
		if !strings.HasPrefix(p, "docker/registry/v2/") {
			t.Errorf("store file %s outside docker/registry/v2/", p)
		}
	}

	content, ok := files[link]
	if !ok {
		t.Fatalf("referrer link %s missing", link)
	}

	if string(content) != sbom.ManifestDigest {
		t.Errorf("referrer link holds %q, want %q", content, sbom.ManifestDigest)
	}

	resp, body = get(t, baseUrl+"/v2/_catalog")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET catalog: status %d, body %s", resp.StatusCode, body)
	}

	var catalog catalogJson
	if err := json.Unmarshal(body, &catalog); err != nil {
		t.Fatalf("decode catalog %s: %v", body, err)
	}

	if !slices.Equal(catalog.Repositories, []string{repo}) {
		t.Errorf("catalog %v, want [%s]", catalog.Repositories, repo)
	}

	resp, body = registrytest.DeleteManifest(t, baseUrl, repo, sbom.ManifestDigest)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE artifact: status %d, body %s", resp.StatusCode, body)
	}

	if got := getReferrers(t, baseUrl, repo, img.ManifestDigest); len(got) != 0 {
		t.Errorf("referrers after delete: %+v, want none", got)
	}

	if _, ok := st.files(t)[link]; ok {
		t.Errorf("referrer link %s remains after delete", link)
	}
}

func TestServerReferrersReadOnly(t *testing.T) {
	forEachKind(t, registryKinds, testServerReferrersReadOnly)
}

func testServerReferrersReadOnly(t *testing.T, st testStore) {
	const repo = "docker.io/library/ubuntu"

	img := registrytest.NewImage(t, "read-only-subject")
	sbom := registrytest.NewArtifact(t, "sbom", "application/sbom", img)
	other := registrytest.NewArtifact(t, "other", "application/sbom", img)

	func() {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		running, err := server.Start(ctx, newConfigOn(st.inner(t)), "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		// A failed push still stops the server before the second one opens
		// the same directory.
		defer func() {
			cancel()

			_ = running.Wait()
		}()

		baseUrl := "http://" + running.Addr().String()
		registrytest.Push(t, baseUrl, repo, "latest", img)
		registrytest.Push(t, baseUrl, repo, "sbom", sbom)
		registrytest.PushBlob(t, baseUrl, repo, other.Layer)

		cancel()

		if err := running.Wait(); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	}()

	cfg := newConfigOn(st.inner(t))
	cfg.ReadOnly = true
	baseUrl := startServerWith(t, cfg)

	resp, body := putManifest(t, baseUrl, repo, other.ManifestDigest, other.Manifest)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT in read-only mode: status %d, want 405, body %s", resp.StatusCode, body)
	}

	if got := resp.Header.Get("OCI-Subject"); got != "" {
		t.Errorf("PUT in read-only mode: OCI-Subject %q, want none", got)
	}

	got := getReferrers(t, baseUrl, repo, img.ManifestDigest)
	if len(got) != 1 || got[0].Digest != sbom.ManifestDigest {
		t.Errorf("referrers in read-only mode: %+v, want only %s", got, sbom.ManifestDigest)
	}
}

func TestServerShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	running, err := server.Start(
		ctx,
		newConfig(t, t.TempDir()),
		"127.0.0.1:0",
	)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := running.Addr().String()

	resp, body := get(t, "http://"+addr+"/v2/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
	}

	cancel()

	if err := running.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = conn.Close()

		t.Fatalf("dial %s after shutdown: connected, want refused", addr)
	}
}

func TestStartListenError(t *testing.T) {
	_, err := server.Start(
		t.Context(),
		newConfig(t, t.TempDir()),
		"127.0.0.1:-1",
	)
	if err == nil {
		t.Fatal("Start: expected an error for an invalid address, got nil")
	}
}

func TestNewIndexWithoutManifests(t *testing.T) {
	driver := newDriver(t, t.TempDir())

	_, err := server.New(
		t.Context(),
		server.Config{Driver: driver, Index: registrylayout.New(driver)},
	)
	if err == nil {
		t.Fatal("New: expected an error for Index without Manifests, got nil")
	}
}

func TestNewNilDriver(t *testing.T) {
	if _, err := server.New(t.Context(), server.Config{}); err == nil {
		t.Fatal("New: expected an error for a nil Driver, got nil")
	}
}

func startServer(t *testing.T, dir string) string {
	t.Helper()

	return startServerWith(t, newConfig(t, dir))
}

func startServerWith(t *testing.T, cfg server.Config) string {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())

	running, err := server.Start(ctx, cfg, "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() {
		cancel()

		if err := running.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
	})

	return "http://" + running.Addr().String()
}

// newConfig serves the referrers API from the same driver the registry
// stores through.
func newConfig(t *testing.T, dir string) server.Config {
	t.Helper()

	return newConfigOn(newDriver(t, dir))
}

func newConfigOn(driver storagedriver.StorageDriver) server.Config {
	store := registrylayout.New(driver)

	return server.Config{Driver: driver, Index: store, Manifests: store}
}

func newDriver(t *testing.T, dir string) *vrootdriver.Driver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}

func putManifest(
	t *testing.T,
	baseUrl, repo, reference string,
	manifest []byte,
) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		baseUrl+"/v2/"+repo+"/manifests/"+reference,
		bytes.NewReader(manifest),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", registrytest.MediaTypeImageManifest)

	return registrytest.Do(t, req)
}

func getReferrers(t *testing.T, baseUrl, repo, dgst string) []referrerJson {
	t.Helper()

	resp, body := registrytest.GetReferrers(t, baseUrl, repo, dgst, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET referrers %s@%s: status %d, body %s", repo, dgst, resp.StatusCode, body)
	}

	var idx referrersJson
	if err := json.Unmarshal(body, &idx); err != nil {
		t.Fatalf("decode referrers %s: %v", body, err)
	}

	return idx.Manifests
}

type referrersJson struct {
	Manifests []referrerJson `json:"manifests"`
}

type referrerJson struct {
	MediaType    string            `json:"mediaType"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType"`
	Annotations  map[string]string `json:"annotations"`
}

type catalogJson struct {
	Repositories []string `json:"repositories"`
}

func encoded(dgst string) string {
	_, hex, _ := strings.Cut(dgst, ":")
	return hex
}

func get(t *testing.T, u string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	return registrytest.Do(t, req)
}
