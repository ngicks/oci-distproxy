package server_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

// aliasImage is an image whose layer is uploaded and named by its sha512
// digest.
type aliasImage struct {
	config, layer  []byte
	layerSha256    string
	layerSha512    string
	manifest       []byte
	manifestDigest string
}

func newAliasImage(seed string) aliasImage {
	config := fmt.Appendf(nil, `{"architecture":"amd64","os":"linux","seed":%q}`, seed)
	layer := []byte("layer pushed by its sha512 digest for " + seed)
	layerSha512 := registrytest.Sha512Digest(layer)

	manifest := fmt.Appendf(
		nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":%q,"digest":%q,"size":%d},`+
			`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
		registrytest.MediaTypeImageManifest,
		registrytest.MediaTypeImageConfig, registrytest.Digest(config), len(config),
		registrytest.MediaTypeImageLayer, layerSha512, len(layer),
	)

	return aliasImage{
		config:         config,
		layer:          layer,
		layerSha256:    registrytest.Digest(layer),
		layerSha512:    layerSha512,
		manifest:       manifest,
		manifestDigest: registrytest.Digest(manifest),
	}
}

func (img aliasImage) push(t *testing.T, baseUrl, repo string) {
	t.Helper()

	registrytest.PushBlob(t, baseUrl, repo, img.config)
	registrytest.PushBlobAs(t, baseUrl, repo, img.layerSha512, img.layer)
	registrytest.PushManifest(
		t, baseUrl, repo, "v1", registrytest.MediaTypeImageManifest, img.manifest,
	)
}

// assertPull pulls the image from repo the way a client does: the manifest
// by tag, then each blob by the digest the manifest names.
func (img aliasImage) assertPull(t *testing.T, baseUrl, repo string) {
	t.Helper()

	resp, body := registrytest.GetManifest(t, baseUrl, repo, "v1")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, img.manifest) {
		t.Errorf("GET manifest v1 of %s: status %d, body equal %v",
			repo, resp.StatusCode, bytes.Equal(body, img.manifest))
	}

	for dgst, want := range map[string][]byte{
		registrytest.Digest(img.config): img.config,
		img.layerSha512:                 img.layer,
	} {
		resp, body := registrytest.GetBlob(t, baseUrl, repo, dgst)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) {
			t.Errorf("GET blob %s of %s: status %d, body equal %v",
				dgst, repo, resp.StatusCode, bytes.Equal(body, want))
		}
	}
}

// TestExportAliasDigest uploads a layer by its sha512 digest and pushes a
// manifest that names it so. The export layouts store the layer under both
// digests, which keeps the sha512 digest after a restart.
func TestExportAliasDigest(t *testing.T) {
	for _, c := range exportCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()
			rec := &logRecorder{}
			img := newAliasImage("alias")
			newCfg := func() server.Config {
				cfg := newExportConfig(
					t, dir, c.layout, true, exportlayout.WithLogger(rec.logger()),
				)
				cfg.Logger = rec.logger()

				return cfg
			}

			baseUrl, stop := startStoppable(t, newCfg())
			img.push(t, baseUrl, ubuntu)

			// Each digest answers as itself, because the pool holds a file of
			// each.
			for _, dgst := range []string{img.layerSha512, img.layerSha256} {
				resp, body := registrytest.GetBlob(t, baseUrl, ubuntu, dgst)
				if resp.StatusCode != http.StatusOK || !bytes.Equal(body, img.layer) ||
					resp.Header.Get("Docker-Content-Digest") != dgst {
					t.Errorf("GET blob %s: status %d, digest %q, body equal %v",
						dgst, resp.StatusCode, resp.Header.Get("Docker-Content-Digest"),
						bytes.Equal(body, img.layer))
				}
			}

			for _, dgst := range []string{img.layerSha256, img.layerSha512} {
				got, err := os.ReadFile(filepath.Join(dir, c.blobFile(dgst)))
				if err != nil || !bytes.Equal(got, img.layer) {
					t.Errorf("%s: equal %v, %v, want the layer", c.blobFile(dgst),
						bytes.Equal(got, img.layer), err)
				}
			}

			assertStoredTwiceWarnings(t, rec, img)

			// A repeated upload, in the repository and in another one, finds
			// both pool files and rewrites nothing.
			backdate(t, dir)
			before := snapshot(t, dir)

			registrytest.PushBlobAs(t, baseUrl, ubuntu, img.layerSha512, img.layer)
			registrytest.PushBlobAs(t, baseUrl, app, img.layerSha512, img.layer)

			resp := registrytest.MountBlob(t, baseUrl, "ghcr.io/owner/mounted", ubuntu,
				img.layerSha512)
			if resp.StatusCode != http.StatusCreated {
				t.Errorf("mount %s: status %d, want 201", img.layerSha512, resp.StatusCode)
			}

			assertUnchanged(t, before, snapshot(t, dir))
			assertStoredTwiceWarnings(t, rec, img)
			img.push(t, baseUrl, app)

			stop()

			baseUrl = startServerWith(t, newCfg())

			for _, repo := range []string{ubuntu, app} {
				img.assertPull(t, baseUrl, repo)
			}

			assertStatus(t, baseUrl+"/v2/"+ubuntu+"/blobs/"+img.layerSha256, http.StatusOK)
		})
	}
}

// TestExportAliasDeleteIndependent checks that a delete by one digest of a
// blob leaves the other digest of the same bytes present.
func TestExportAliasDeleteIndependent(t *testing.T) {
	for _, c := range exportCases {
		t.Run(string(c.layout), func(t *testing.T) {
			baseUrl := startServerWith(t, newExportConfig(t, t.TempDir(), c.layout, false))
			img := newAliasImage("delete")
			img.push(t, baseUrl, ubuntu)

			resp, body := registrytest.DeleteBlob(t, baseUrl, ubuntu, img.layerSha512)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE %s: status %d, body %s", img.layerSha512, resp.StatusCode, body)
			}

			assertHead(t, baseUrl, ubuntu, img.layerSha512, http.StatusNotFound)
			assertHead(t, baseUrl, ubuntu, img.layerSha256, http.StatusOK)

			registrytest.PushBlobAs(t, baseUrl, ubuntu, img.layerSha512, img.layer)

			resp, body = registrytest.DeleteBlob(t, baseUrl, ubuntu, img.layerSha256)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE %s: status %d, body %s", img.layerSha256, resp.StatusCode, body)
			}

			assertHead(t, baseUrl, ubuntu, img.layerSha256, http.StatusNotFound)
			assertHead(t, baseUrl, ubuntu, img.layerSha512, http.StatusOK)
		})
	}
}

// TestRegistryAliasDigestSurvivesRestart runs the sha512 upload on the
// registry layout, which keeps the alias as a link file of its own.
func TestRegistryAliasDigestSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	img := newAliasImage("registry")

	baseUrl, stop := startStoppable(t, newExportConfig(t, dir, exportlayout.Registry, true))
	img.push(t, baseUrl, ubuntu)
	stop()

	baseUrl = startServerWith(t, newExportConfig(t, dir, exportlayout.Registry, true))
	img.assertPull(t, baseUrl, ubuntu)
}

func assertStoredTwiceWarnings(t *testing.T, rec *logRecorder, img aliasImage) {
	t.Helper()

	var got []map[string]any

	for _, e := range rec.entries(t) {
		if msg, _ := e["msg"].(string); strings.Contains(msg, "stored twice") {
			got = append(got, e)
		}
	}

	if len(got) != 1 {
		t.Fatalf("stored-twice warnings: %v, want one", got)
	}

	e := got[0]
	if e["level"] != "WARN" || e["repository"] != ubuntu || e["digest"] != img.layerSha512 ||
		e["canonical"] != img.layerSha256 || e["size"] != float64(len(img.layer)) {
		t.Errorf("stored-twice warning: %v", e)
	}
}

func assertHead(t *testing.T, baseUrl, repo, dgst string, want int) {
	t.Helper()

	if resp := registrytest.HeadBlob(t, baseUrl, repo, dgst); resp.StatusCode != want {
		t.Errorf("HEAD %s in %s: status %d, want %d", dgst, repo, resp.StatusCode, want)
	}
}
