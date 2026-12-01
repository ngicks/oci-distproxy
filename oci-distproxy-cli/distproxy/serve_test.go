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
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServePushStoresInDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	pr, pw := io.Pipe()
	done := make(chan error, 1)

	go func() {
		cfg := DefaultConfig()
		cfg.Serve.Dir = dir
		cfg.Serve.Addr = "127.0.0.1:0"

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

	baseUrl := "http://" + addr

	resp, body := send(t, http.MethodGet, baseUrl+"/v2/", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
	}

	const repo = "docker.io/library/ubuntu"

	config := []byte(
		`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`,
	)
	layer := []byte("layer")

	pushBlob(t, baseUrl, repo, config)
	pushBlob(t, baseUrl, repo, layer)

	manifest := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		mediaTypeImageManifest,
		digest(config), len(config),
		digest(layer), len(layer),
	)

	resp, body = send(
		t,
		http.MethodPut,
		baseUrl+"/v2/"+repo+"/manifests/v1",
		mediaTypeImageManifest,
		manifest,
	)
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

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve after cancel: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Serve did not return after cancel")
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

const mediaTypeImageManifest = "application/vnd.oci.image.manifest.v1+json"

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
