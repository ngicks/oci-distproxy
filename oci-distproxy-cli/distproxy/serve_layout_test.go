package distproxy

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeLayouts(t *testing.T) {
	for layout, markers := range map[string][]string{
		"registry":     {"docker/registry/v2/blobs", "docker/registry/v2/repositories"},
		"modified-oci": {"refs/" + testRepo + "/_tag/v1/index.json", "blobs/sha256"},
		"flat":         {"refset.json", strings.Replace(digest(testLayer), ":", "_", 1)},
	} {
		t.Run(layout, func(t *testing.T) {
			dir := pushedStore(t, layout)

			for _, p := range markers {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
					t.Errorf("store: %v", err)
				}
			}

			cfg := DefaultConfig()
			cfg.Store.Dir = dir
			cfg.Store.Layout = layout
			cfg.Serve.ReadOnly = true

			baseUrl, stop := startServe(t, cfg)

			resp, body := send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/v1", "", nil)
			if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest()) {
				t.Errorf("GET manifest after restart: status %d, body %s", resp.StatusCode, body)
			}

			if err := stop(); err != nil {
				t.Errorf("Serve after cancel: %v", err)
			}
		})
	}
}

func TestServeLayoutMismatch(t *testing.T) {
	dir := pushedStore(t, "registry")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = "flat"
	cfg.Serve.Addr = "127.0.0.1:0"

	err := Serve(testDeadline(t), cfg, io.Discard)
	if err == nil {
		t.Fatal("Serve on a registry store with layout flat = nil, want an error")
	}

	for _, want := range []string{`"registry"`, `"flat"`, dir, "--layout registry"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %s", err, want)
		}
	}

	if _, err := os.Stat(filepath.Join(dir, "refset.json")); err == nil {
		t.Error("the refused start wrote refset.json")
	}
}

func TestServeLayoutWarnings(t *testing.T) {
	dir := t.TempDir()

	err := os.WriteFile(
		filepath.Join(dir, "refset.json"),
		[]byte(`{"refs":{},"from_the_future":1}`),
		0o644,
	)
	if err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = "flat"
	// The listen address fails after the store is opened, so Serve returns
	// with the warnings written.
	cfg.Serve.Addr = "127.0.0.1:-1"

	var stderr bytes.Buffer

	if err := Serve(testDeadline(t), cfg, &stderr); err == nil {
		t.Fatal("Serve on an invalid address = nil, want an error")
	}

	if !strings.HasPrefix(stderr.String(), "warning: ") ||
		!strings.Contains(stderr.String(), "from_the_future") {
		t.Errorf("stderr = %q, want a warning line naming from_the_future", stderr.String())
	}
}

// pushedStore pushes the test image as testRepo:v1 into a new directory
// store of layout and returns the directory after the server stopped.
func pushedStore(t *testing.T, layout string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = layout

	baseUrl, stop := startServe(t, cfg)

	resp, body := pushImage(t, baseUrl, testRepo, "v1")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	return dir
}
