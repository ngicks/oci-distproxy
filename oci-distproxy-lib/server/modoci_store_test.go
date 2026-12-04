package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

const app = "ghcr.io/owner/app"

func TestModociBlobsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	img := registrytest.NewImage(t, "restart")

	baseUrl, stop := startStoppable(t, newModociConfig(t, dir, false))
	registrytest.PushBlob(t, baseUrl, ubuntu, img.Config)
	registrytest.PushBlob(t, baseUrl, ubuntu, img.Layer)
	stop()

	baseUrl = startServerWith(t, newModociConfig(t, dir, false))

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
}

func TestModociBlobDelete(t *testing.T) {
	dir := t.TempDir()
	baseUrl := startServerWith(t, newModociConfig(t, dir, false))
	blob := []byte("blob to delete")
	dgst := registrytest.Digest(blob)

	registrytest.PushBlob(t, baseUrl, ubuntu, blob)

	resp, body := registrytest.DeleteBlob(t, baseUrl, ubuntu, dgst)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE blob: status %d, body %s", resp.StatusCode, body)
	}

	if resp := registrytest.HeadBlob(
		t,
		baseUrl,
		ubuntu,
		dgst,
	); resp.StatusCode != http.StatusNotFound {
		t.Errorf("HEAD in %s after delete: status %d, want 404", ubuntu, resp.StatusCode)
	}

	if resp := registrytest.HeadBlob(t, baseUrl, app, dgst); resp.StatusCode != http.StatusOK {
		t.Errorf("HEAD in %s: status %d, want 200", app, resp.StatusCode)
	}

	if _, err := os.Stat(filepath.Join(dir, "blobs", "sha256", encoded(dgst))); err != nil {
		t.Errorf("pool file after delete: %v", err)
	}

	registrytest.PushBlob(t, baseUrl, ubuntu, blob)

	if resp := registrytest.HeadBlob(t, baseUrl, ubuntu, dgst); resp.StatusCode != http.StatusOK {
		t.Errorf("HEAD in %s after upload: status %d, want 200", ubuntu, resp.StatusCode)
	}
}

func TestModociWriteOnce(t *testing.T) {
	dir := t.TempDir()
	baseUrl := startServerWith(t, newModociConfig(t, dir, true))

	pushGolden(t, baseUrl)

	backdate(t, dir)
	before := snapshot(t, dir)

	// pushGolden uploads every blob in full again.
	pushGolden(t, baseUrl)

	assertUnchanged(t, before, snapshot(t, dir))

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
}

// TestModociSkopeoReadsRefs checks that skopeo reads a ref directory of the
// store as an OCI image layout with the shared blob directory.
func TestModociSkopeoReadsRefs(t *testing.T) {
	skopeo, err := exec.LookPath("skopeo")
	if err != nil {
		t.Skip("skopeo is not on PATH; the modified-oci layout is not checked against it")
	}

	dir := t.TempDir()
	baseUrl := startServerWith(t, newModociConfig(t, dir, false))
	g := pushGolden(t, baseUrl)

	amd64 := g.index.Images[0]
	refs := filepath.Join(dir, "refs", filepath.FromSlash(ubuntu))

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"tag", filepath.Join(refs, "_tag", "24.04")},
		{"digest", filepath.Join(refs, "_sha256", encoded(amd64.ManifestDigest))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")

			// The platform override keeps the choice among the index
			// entries independent of the host.
			cmd := exec.CommandContext(t.Context(), skopeo,
				"--insecure-policy", "--override-os", "linux", "--override-arch", "amd64",
				"copy", "--src-shared-blob-dir", filepath.Join(dir, "blobs"),
				"oci:"+tc.dir, "dir:"+out,
			)
			cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir())

			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("skopeo copy: %v\n%s", err, b)
			}

			manifest, err := os.ReadFile(filepath.Join(out, "manifest.json"))
			if err != nil {
				t.Fatalf("copied manifest: %v", err)
			}

			if !bytes.Equal(manifest, amd64.Manifest) {
				t.Errorf("copied manifest %s, want the amd64 manifest %s", manifest, amd64.Manifest)
			}

			layer, err := os.ReadFile(filepath.Join(out, encoded(registrytest.Digest(amd64.Layer))))
			if err != nil || !bytes.Equal(layer, amd64.Layer) {
				t.Errorf("copied layer %q, %v, want %q", layer, err, amd64.Layer)
			}
		})
	}
}
