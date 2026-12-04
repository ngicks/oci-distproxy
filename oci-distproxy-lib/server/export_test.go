package server_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

func TestExportPullBack(t *testing.T) {
	for _, c := range exportCases {
		t.Run(string(c.layout), func(t *testing.T) {
			baseUrl := startServerWith(t, newExportConfig(t, t.TempDir(), c.layout, false))
			assertPullBack(t, baseUrl, pushGolden(t, baseUrl))
		})
	}
}

func assertPullBack(t *testing.T, baseUrl string, g goldenPush) {
	t.Helper()

	manifests := map[string][]byte{
		"24.04":                g.index.Manifest,
		g.index.ManifestDigest: g.index.Manifest,
		g.sbom.ManifestDigest:  g.sbom.Manifest,
	}

	blobs := [][]byte{g.sbom.Config, g.sbom.Layer}

	for _, img := range g.index.Images {
		manifests[img.ManifestDigest] = img.Manifest
		blobs = append(blobs, img.Config, img.Layer)
	}

	for ref, want := range manifests {
		resp, body := registrytest.GetManifest(t, baseUrl, ubuntu, ref)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) ||
			resp.Header.Get("Docker-Content-Digest") != registrytest.Digest(want) {
			t.Errorf("GET manifest %s: status %d, digest %q, body equal %v",
				ref, resp.StatusCode, resp.Header.Get("Docker-Content-Digest"),
				bytes.Equal(body, want))
		}
	}

	for _, want := range blobs {
		dgst := registrytest.Digest(want)

		resp, body := registrytest.GetBlob(t, baseUrl, ubuntu, dgst)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) ||
			resp.Header.Get("Docker-Content-Digest") != dgst {
			t.Errorf("GET blob %s: status %d, body equal %v", dgst, resp.StatusCode,
				bytes.Equal(body, want))
		}
	}
}

func TestExportListing(t *testing.T) {
	for _, c := range exportCases {
		t.Run(string(c.layout), func(t *testing.T) {
			baseUrl := startServerWith(t, newExportConfig(t, t.TempDir(), c.layout, false))

			assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{})

			img := registrytest.NewImage(t, "listing")
			for _, tag := range []string{"b", "a", "_c"} {
				registrytest.Push(t, baseUrl, ubuntu, tag, img)
			}

			// A repository whose manifests have no tag is still in the
			// catalog.
			registrytest.Push(t, baseUrl, app, img.ManifestDigest, img)
			// Blobs alone make no repository.
			registrytest.PushBlob(t, baseUrl, "docker.io/library/blobs-only", img.Layer)

			assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{ubuntu, app})
			assertJsonList(t, baseUrl+"/v2/_catalog?n=1", "repositories", []string{ubuntu})
			assertJsonList(t, baseUrl+"/v2/_catalog?n=1&last="+ubuntu, "repositories",
				[]string{app})
			assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags",
				[]string{"_c", "a", "b"})
			assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list?n=1&last=_c", "tags",
				[]string{"a"})
			assertStatus(t, baseUrl+"/v2/"+app+"/tags/list", http.StatusNotFound)

			resp, body := registrytest.DeleteManifest(t, baseUrl, ubuntu, "a")
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE tag a: status %d, body %s", resp.StatusCode, body)
			}

			assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{"_c", "b"})

			resp, body = registrytest.DeleteManifest(t, baseUrl, ubuntu, "a")
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("second DELETE tag a: status %d, body %s, want 404",
					resp.StatusCode, body)
			}

			// Deleting the manifest by digest removes its remaining tags too.
			resp, body = registrytest.DeleteManifest(t, baseUrl, ubuntu, img.ManifestDigest)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE %s: status %d, body %s", img.ManifestDigest, resp.StatusCode, body)
			}

			if c.keepsEmptiedTags {
				assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{})
			} else {
				assertStatus(t, baseUrl+"/v2/"+ubuntu+"/tags/list", http.StatusNotFound)
			}

			assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{app})
		})
	}
}

func TestExportReferrersSurviveRestart(t *testing.T) {
	for _, c := range exportCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startStoppable(t, newExportConfig(t, dir, c.layout, false))
			g := pushGolden(t, baseUrl)

			assertReferrer(t, baseUrl, g)
			stop()

			baseUrl = startServerWith(t, newExportConfig(t, dir, c.layout, false))
			assertReferrer(t, baseUrl, g)
			assertPullBack(t, baseUrl, g)

			resp, body := registrytest.DeleteManifest(t, baseUrl, ubuntu, g.sbom.ManifestDigest)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE artifact: status %d, body %s", resp.StatusCode, body)
			}

			if got := getReferrers(t, baseUrl, ubuntu, g.index.ManifestDigest); len(got) != 0 {
				t.Errorf("referrers after delete: %+v, want none", got)
			}

			// Only the pool blob of the artifact manifest still names it.
			sbom := encoded(g.sbom.ManifestDigest)
			for p, content := range storeFiles(t, dir) {
				if p != c.blobFile(g.sbom.ManifestDigest) &&
					(strings.Contains(p, sbom) || bytes.Contains(content, []byte(sbom))) {
					t.Errorf("%s names the deleted artifact after delete", p)
				}
			}
		})
	}
}

func assertStatus(t *testing.T, u string, want int) {
	t.Helper()

	if resp, body := get(t, u); resp.StatusCode != want {
		t.Errorf("GET %s: status %d, body %s, want %d", u, resp.StatusCode, body, want)
	}
}
