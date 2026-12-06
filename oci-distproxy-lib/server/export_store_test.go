package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

func TestExportBlobsSurviveRestart(t *testing.T) {
	for _, c := range exportCases {
		t.Run(c.name, func(t *testing.T) {
			st := c.newStore(t)
			img := registrytest.NewImage(t, "restart")

			baseUrl, stop := startStoppable(t, c.config(t, st, false))
			registrytest.PushBlob(t, baseUrl, ubuntu, img.Config)
			registrytest.PushBlob(t, baseUrl, ubuntu, img.Layer)
			stop()

			baseUrl = startServerWith(t, c.config(t, st, false))

			for _, repo := range []string{ubuntu, app} {
				for _, blob := range [][]byte{img.Config, img.Layer} {
					resp := registrytest.HeadBlob(t, baseUrl, repo, registrytest.Digest(blob))
					if resp.StatusCode != http.StatusOK {
						t.Errorf("HEAD %s in %s: status %d, want 200",
							registrytest.Digest(blob), repo, resp.StatusCode)
					}
				}
			}

			registrytest.PushManifest(
				t, baseUrl, ubuntu, "v1", registrytest.MediaTypeImageManifest, img.Manifest,
			)
		})
	}
}

func TestExportBlobDelete(t *testing.T) {
	for _, c := range exportCases {
		t.Run(c.name, func(t *testing.T) {
			st := c.newStore(t)
			baseUrl := startServerWith(t, c.config(t, st, false))
			blob := []byte("blob to delete")
			dgst := registrytest.Digest(blob)

			registrytest.PushBlob(t, baseUrl, ubuntu, blob)

			resp, body := registrytest.DeleteBlob(t, baseUrl, ubuntu, dgst)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE blob: status %d, body %s", resp.StatusCode, body)
			}

			if resp := registrytest.HeadBlob(t, baseUrl, ubuntu, dgst); resp.StatusCode !=
				http.StatusNotFound {
				t.Errorf("HEAD in %s after delete: status %d, want 404", ubuntu, resp.StatusCode)
			}

			if resp := registrytest.HeadBlob(t, baseUrl, app, dgst); resp.StatusCode !=
				http.StatusOK {
				t.Errorf("HEAD in %s: status %d, want 200", app, resp.StatusCode)
			}

			if _, ok := st.files(t)[c.blobFile(dgst)]; !ok {
				t.Errorf("pool file %s missing after delete", c.blobFile(dgst))
			}

			registrytest.PushBlob(t, baseUrl, ubuntu, blob)

			if resp := registrytest.HeadBlob(t, baseUrl, ubuntu, dgst); resp.StatusCode !=
				http.StatusOK {
				t.Errorf("HEAD in %s after upload: status %d, want 200", ubuntu, resp.StatusCode)
			}
		})
	}
}

func TestExportWriteOnce(t *testing.T) {
	for _, c := range exportCases {
		t.Run(c.name, func(t *testing.T) {
			st := c.newStore(t)
			baseUrl := startServerWith(t, c.config(t, st, true))

			// The first push proves that the store sees writes at all.
			if got := st.writes(t, func() { pushGolden(t, baseUrl) }); len(got) == 0 {
				t.Fatal("first push: no store file written")
			}

			// pushGolden uploads every blob in full again.
			assertNoWrites(t, st, func() { pushGolden(t, baseUrl) })

			other := registrytest.NewImage(t, "write-once-other")
			registrytest.PushBlob(t, baseUrl, ubuntu, other.Config)
			registrytest.PushBlob(t, baseUrl, ubuntu, other.Layer)

			resp, body := putManifest(t, baseUrl, ubuntu, "24.04", other.Manifest)
			if resp.StatusCode != http.StatusConflict {
				t.Fatalf("PUT another manifest as 24.04: status %d, want 409, body %s",
					resp.StatusCode, body)
			}

			var errs errorsJson
			if err := json.Unmarshal(body, &errs); err != nil || len(errs.Errors) != 1 ||
				errs.Errors[0].Code != "DENIED" {
				t.Errorf("PUT another manifest as 24.04: body %s, want one DENIED error", body)
			}
		})
	}
}
