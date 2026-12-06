package prune_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

// assertServes pulls every manifest of f by tag and digest and every blob,
// and looks up the referrers of the index.
func assertServes(t *testing.T, baseUrl string, f fixture) {
	t.Helper()

	type pull struct {
		repo, reference string
		manifest        []byte
	}

	pulls := []pull{
		{ubuntu, "24.04", f.index.Manifest},
		{ubuntu, f.index.ManifestDigest, f.index.Manifest},
		{ubuntu, "solo", f.solo.Manifest},
		{ubuntu, f.solo.ManifestDigest, f.solo.Manifest},
		{ubuntu, f.sbom.ManifestDigest, f.sbom.Manifest},
		{app, f.byDigest.ManifestDigest, f.byDigest.Manifest},
	}

	blobs := map[string][][]byte{
		ubuntu: {f.solo.Config, f.solo.Layer, f.sbom.Config, f.sbom.Layer},
		app:    {f.byDigest.Config, f.byDigest.Layer},
	}

	for _, img := range f.index.Images {
		pulls = append(pulls, pull{ubuntu, img.ManifestDigest, img.Manifest})
		blobs[ubuntu] = append(blobs[ubuntu], img.Config, img.Layer)
	}

	for _, p := range pulls {
		resp, body := registrytest.GetManifest(t, baseUrl, p.repo, p.reference)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, p.manifest) {
			t.Errorf("GET manifest %s:%s: status %d, body %s", p.repo, p.reference,
				resp.StatusCode, body)
		}

		if got, want := resp.Header.Get("Docker-Content-Digest"),
			registrytest.Digest(p.manifest); got != want {
			t.Errorf("GET manifest %s:%s: digest %s, want %s", p.repo, p.reference, got, want)
		}
	}

	for repo, list := range blobs {
		for _, b := range list {
			resp, body := registrytest.GetBlob(t, baseUrl, repo, registrytest.Digest(b))
			if resp.StatusCode != http.StatusOK || !bytes.Equal(body, b) {
				t.Errorf("GET blob %s@%s: status %d", repo, registrytest.Digest(b), resp.StatusCode)
			}
		}
	}

	resp, body := registrytest.GetReferrers(t, baseUrl, ubuntu, f.index.ManifestDigest, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET referrers: status %d, body %s", resp.StatusCode, body)
	}

	var idx referrersJson
	if err := json.Unmarshal(body, &idx); err != nil {
		t.Fatalf("decode referrers %s: %v", body, err)
	}

	if len(idx.Manifests) != 1 || idx.Manifests[0].Digest != f.sbom.ManifestDigest {
		t.Errorf("referrers of the index: %s, want the sbom", body)
	}
}

type referrersJson struct {
	Manifests []descriptorJson `json:"manifests"`
}

type descriptorJson struct {
	Digest string `json:"digest"`
}
