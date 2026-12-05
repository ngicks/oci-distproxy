package distproxy

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServePushStoresInDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir

	baseUrl, stop := startServe(t, cfg)

	resp, body := send(t, http.MethodGet, baseUrl+"/v2/", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
	}

	resp, body = pushImage(t, baseUrl, testRepo, "v1")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	for _, p := range []string{
		"docker/registry/v2/blobs",
		"docker/registry/v2/repositories/docker.io/library/ubuntu",
	} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Errorf("store: %v", err)
		}
	}

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}
}

func TestServeReadOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir

	baseUrl, stop := startServe(t, cfg)

	resp, body := pushImage(t, baseUrl, testRepo, "v1")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	cfg.Serve.ReadOnly = true

	baseUrl, stop = startServe(t, cfg)

	resp, body = send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/v1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET manifest on a read-only store: status %d, body %s", resp.StatusCode, body)
	}

	resp, body = send(
		t,
		http.MethodPut,
		baseUrl+"/v2/"+testRepo+"/manifests/v2",
		mediaTypeImageManifest,
		testManifest(),
	)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT manifest on a read-only store: status %d, body %s", resp.StatusCode, body)
	}

	resp, body = send(t, http.MethodPost, baseUrl+"/v2/"+testRepo+"/blobs/uploads/", "", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST upload on a read-only store: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}
}

func TestServeReadOnlyCreatesNoStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Serve.Addr = "127.0.0.1:0"
	cfg.Serve.ReadOnly = true

	if err := Serve(testDeadline(t), cfg, io.Discard); err == nil {
		t.Error("Serve on a missing read-only store directory = nil, want an error")
	}

	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat store directory: %v, want %v", err, fs.ErrNotExist)
	}
}

func TestServeNoDir(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Serve.Addr = "127.0.0.1:0"

	var stderr bytes.Buffer

	err := Serve(testDeadline(t), cfg, &stderr)
	if !errors.Is(err, errNoStore) {
		t.Fatalf("Serve = %v, want %v", err, errNoStore)
	}

	for _, want := range []string{"--dir", "store.dir", "OCI_DISTPROXY_STORE_DIR", "--tar", "--url"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}

	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}
