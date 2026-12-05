package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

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
