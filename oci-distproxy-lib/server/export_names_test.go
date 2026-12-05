package server_test

import (
	"net/http"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

// TestExportNestedRepositoryNames pushes to repositories whose names are
// prefixes of each other. A bucket has no directories, so a key prefix
// "x/a/b" also matches the keys of "x/a/bc" unless a listing ends it with a
// slash.
func TestExportNestedRepositoryNames(t *testing.T) {
	const (
		ab  = "example.com/a/b"
		abc = "example.com/a/b/c"
		aBc = "example.com/a/bc"
	)

	for _, c := range exportCases {
		t.Run(c.name, func(t *testing.T) {
			baseUrl := startServerWith(t, c.config(t, c.newStore(t), false))

			imgs := map[string]registrytest.Image{}
			for _, repo := range []string{aBc, abc, ab} {
				imgs[repo] = registrytest.NewImage(t, "nested "+repo)
				registrytest.Push(t, baseUrl, repo, "v1", imgs[repo])
			}

			registrytest.Push(t, baseUrl, ab, "v2", imgs[ab])

			assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{ab, abc, aBc})
			assertJsonList(t, baseUrl+"/v2/"+ab+"/tags/list", "tags", []string{"v1", "v2"})
			assertJsonList(t, baseUrl+"/v2/"+abc+"/tags/list", "tags", []string{"v1"})
			assertJsonList(t, baseUrl+"/v2/"+aBc+"/tags/list", "tags", []string{"v1"})

			for repo, img := range imgs {
				for other, otherImg := range imgs {
					if other == repo {
						continue
					}

					resp, _ := registrytest.GetManifest(t, baseUrl, repo, otherImg.ManifestDigest)
					if resp.StatusCode != http.StatusNotFound {
						t.Errorf("GET manifest of %s in %s: status %d, want 404",
							other, repo, resp.StatusCode)
					}
				}

				assertTag(t, baseUrl, repo, "v1", img.ManifestDigest)
			}

			resp, body := registrytest.DeleteManifest(t, baseUrl, ab, imgs[ab].ManifestDigest)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE %s in %s: status %d, body %s",
					imgs[ab].ManifestDigest, ab, resp.StatusCode, body)
			}

			assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{abc, aBc})
			assertJsonList(t, baseUrl+"/v2/"+abc+"/tags/list", "tags", []string{"v1"})
			assertJsonList(t, baseUrl+"/v2/"+aBc+"/tags/list", "tags", []string{"v1"})
			assertTag(t, baseUrl, abc, "v1", imgs[abc].ManifestDigest)
			assertTag(t, baseUrl, aBc, "v1", imgs[aBc].ManifestDigest)
		})
	}
}
