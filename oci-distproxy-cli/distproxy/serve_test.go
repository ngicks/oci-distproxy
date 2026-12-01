package distproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServePushStoresInDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Serve.Dir = dir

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
	cfg.Serve.Dir = dir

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
	cfg.Serve.Dir = dir
	cfg.Serve.Addr = "127.0.0.1:0"
	cfg.Serve.ReadOnly = true

	if err := Serve(t.Context(), cfg, io.Discard); err == nil {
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

	err := Serve(t.Context(), cfg, &stderr)
	if !errors.Is(err, errNoStoreDir) {
		t.Fatalf("Serve = %v, want %v", err, errNoStoreDir)
	}

	if !strings.Contains(err.Error(), "--dir") {
		t.Errorf("error %q does not name --dir", err)
	}

	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

const (
	mediaTypeImageManifest = "application/vnd.oci.image.manifest.v1+json"
	testRepo               = "docker.io/library/ubuntu"
)

var (
	testConfig = []byte(
		`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`,
	)
	testLayer = []byte("layer")
)

// startServe runs Serve on a random port. It returns the base url and a
// function that stops the server and returns what Serve returned.
func startServe(t *testing.T, cfg Config) (baseUrl string, stop func() error) {
	t.Helper()

	cfg.Serve.Addr = "127.0.0.1:0"

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	pr, pw := io.Pipe()
	done := make(chan error, 1)

	go func() {
		err := Serve(ctx, cfg, pw)

		_ = pw.CloseWithError(err)
		done <- err
	}()

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("read listening line: %v", err)
	}
	// The pipe would block Serve on any further write.
	go func() { _, _ = io.Copy(io.Discard, pr) }()

	addr, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "listening on ")
	if !ok {
		t.Fatalf("first line = %q, want prefix %q", line, "listening on ")
	}

	return "http://" + addr, func() error {
		cancel()

		select {
		case err := <-done:
			return err
		case <-time.After(15 * time.Second):
			return errors.New("Serve did not return after cancel")
		}
	}
}

func testManifest() []byte {
	return fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		mediaTypeImageManifest,
		digest(testConfig), len(testConfig),
		digest(testLayer), len(testLayer),
	)
}

// pushImage uploads the test blobs and tags the test manifest. It returns
// the answer to the manifest PUT.
func pushImage(t *testing.T, baseUrl, repo, tag string) (*http.Response, []byte) {
	t.Helper()

	pushBlob(t, baseUrl, repo, testConfig)
	pushBlob(t, baseUrl, repo, testLayer)

	return send(
		t,
		http.MethodPut,
		baseUrl+"/v2/"+repo+"/manifests/"+tag,
		mediaTypeImageManifest,
		testManifest(),
	)
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pushBlob uploads content with a monolithic POST then PUT upload.
func pushBlob(t *testing.T, baseUrl, repo string, content []byte) {
	t.Helper()

	resp, body := send(t, http.MethodPost, baseUrl+"/v2/"+repo+"/blobs/uploads/", "", nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST upload: status %d, body %s", resp.StatusCode, body)
	}

	location, err := resp.Location()
	if err != nil {
		t.Fatalf("POST upload: Location: %v", err)
	}

	// The registry encodes the upload state in the query, so it is kept.
	q := location.Query()
	q.Set("digest", digest(content))
	location.RawQuery = q.Encode()

	resp, body = send(t, http.MethodPut, location.String(), "application/octet-stream", content)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT blob: status %d, body %s", resp.StatusCode, body)
	}
}

func send(
	t *testing.T,
	method, url, contentType string,
	content []byte,
) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(content))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	// The registry answers 404 for an OCI manifest unless the client accepts it.
	req.Header.Set("Accept", mediaTypeImageManifest)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, url, err)
	}

	return resp, body
}
