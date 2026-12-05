package distproxy

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPodmanPushWithPodman pushes through the real podman. The dead proxy in
// the environment reaches podman, so a push that leaves the machine fails.
func TestPodmanPushWithPodman(t *testing.T) {
	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"

	ref := testImageRef(t, "push")
	gzipRef := ref + "-gzip"
	repo, tag, _ := strings.Cut(ref, ":")

	removePodmanImage(t, ref)
	removePodmanImage(t, gzipRef)
	importPodmanImage(t, ref, "first image")

	push := func(image string, options ...string) (int, string) {
		t.Helper()

		var stderr strings.Builder

		code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
			Image: image, Args: append(options, "--quiet"), Stdout: io.Discard, Stderr: &stderr,
		})
		if err != nil {
			t.Fatalf("PodmanPush %s: %v", image, err)
		}

		return code, stderr.String()
	}

	if code, stderr := push(ref); code != 0 {
		t.Fatalf("PodmanPush %s = %d; stderr:\n%s", ref, code, stderr)
	}

	for _, layer := range storedManifest(t, cfg, repo, tag).Layers {
		if layer.MediaType != "application/vnd.oci.image.layer.v1.tar+zstd" {
			t.Errorf("layer media type = %q, want zstd", layer.MediaType)
		}

		for _, key := range []string{
			"io.github.containers.zstd-chunked.manifest-checksum",
			"io.github.containers.zstd-chunked.manifest-position",
			"io.github.containers.zstd-chunked.tarsplit-position",
		} {
			if _, ok := layer.Annotations[key]; !ok {
				t.Errorf("layer annotations %v lack %s", layer.Annotations, key)
			}
		}
	}

	podman(t, "tag", ref, gzipRef)

	if code, stderr := push(gzipRef, "--compression-format", "gzip"); code != 0 {
		t.Fatalf("PodmanPush %s = %d; stderr:\n%s", gzipRef, code, stderr)
	}

	for _, layer := range storedManifest(t, cfg, repo, tag+"-gzip").Layers {
		if layer.MediaType != "application/vnd.oci.image.layer.v1.tar+gzip" {
			t.Errorf("layer media type with gzip = %q, want gzip", layer.MediaType)
		}
	}

	podman(t, "rmi", ref)

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
		Refs: []string{ref}, Args: []string{"--quiet"}, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil || code != 0 || !podmanImageExists(t, ref) {
		t.Errorf("PodmanPull of the pushed %s = %d, %v", ref, code, err)
	}

	importPodmanImage(t, ref, "second image")

	if code, stderr := push(ref); code == 0 || !strings.Contains(stderr, "write-once") {
		t.Errorf(
			"PodmanPush of another image to %s = %d; stderr:\n%s\nwant write-once",
			ref,
			code,
			stderr,
		)
	}
}

// pushedManifest is the part of an image manifest the push test reads.
type pushedManifest struct {
	Layers []pushedLayer `json:"layers"`
}

type pushedLayer struct {
	MediaType   string            `json:"mediaType"`
	Annotations map[string]string `json:"annotations"`
}

// storedManifest reads the manifest repo:tag from the store of cfg.
func storedManifest(t *testing.T, cfg Config, repo, tag string) pushedManifest {
	t.Helper()

	sess := startTestSession(t, cfg, SessionOption{ReadOnly: true})

	req := httptest.NewRequestWithContext(
		t.Context(), http.MethodGet, "/v2/"+repo+"/manifests/"+tag, nil,
	)
	req.Header.Set("Accept", mediaTypeImageManifest)

	rec := httptest.NewRecorder()
	sess.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET manifest %s:%s: status %d, body %s", repo, tag, rec.Code, rec.Body)
	}

	var m pushedManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}

	if len(m.Layers) == 0 {
		t.Fatalf("manifest %s:%s has no layer: %s", repo, tag, rec.Body)
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return m
}

// importPodmanImage imports a layer with one file holding content into the
// podman storage as ref, without network.
func importPodmanImage(t *testing.T, ref, content string) {
	t.Helper()

	name := filepath.Join(t.TempDir(), "layer.tar")
	if err := os.WriteFile(name, tarLayer(t, content), 0o644); err != nil {
		t.Fatal(err)
	}

	podman(t, "import", "--quiet", name, ref)
}

// podman runs the real podman with args and fails the test on an error.
func podman(t *testing.T, args ...string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "podman", args...).CombinedOutput(); err != nil {
		t.Fatalf("podman %q: %v\n%s", args, err, out)
	}
}
