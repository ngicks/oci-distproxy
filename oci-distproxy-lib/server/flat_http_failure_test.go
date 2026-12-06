package server_test

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/fileservertest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// TestFlatHttpTruncatingServer pushes to a file server that keeps only the
// first 4 bytes of each PUT and still answers 201.
func TestFlatHttpTruncatingServer(t *testing.T) {
	for _, allowDelete := range []bool{true, false} {
		t.Run(fmt.Sprintf("delete allowed %v", allowDelete), func(t *testing.T) {
			dir := t.TempDir()
			opts := []fileservertest.Option{fileservertest.WithTruncate(4)}

			if allowDelete {
				opts = append(opts, fileservertest.WithDelete())
			}

			files := fileservertest.Start(t, dir, opts...)
			rec := &logRecorder{}
			cfg, _ := newHttpStoreConfig(t, files, false)
			cfg.Logger = rec.logger()
			baseUrl := startServerWith(t, cfg)

			blob := []byte("twenty bytes of blob")
			name := "/" + flatName(registrytest.Digest(blob))

			status, body := pushBlobErr(t.Context(), baseUrl, ubuntu, blob)
			if status < http.StatusInternalServerError {
				t.Fatalf("push to a truncating server: status %d, body %s, want 5xx", status, body)
			}

			want := []string{name, "stored 4 bytes", "sent 20 bytes"}
			for _, w := range want {
				if !strings.Contains(body, w) {
					t.Errorf("response body %s does not name %q", body, w)
				}
			}

			if !logsContainAll(t, rec, want) {
				t.Errorf("no log entry names %q; logs %s", want, rec.buf.String())
			}

			var deletes int

			for _, r := range files.Requests() {
				if r.Method == http.MethodDelete {
					deletes++

					if r.Path != name {
						t.Errorf("DELETE %s, want only %s", r.Path, name)
					}
				}
			}

			if deletes != 1 {
				t.Errorf("%d DELETE requests, want 1", deletes)
			}

			fi, err := os.Stat(filepath.Join(dir, name))

			switch {
			case allowDelete && err == nil:
				t.Errorf("truncated %s is left on the file server", name)
			case !allowDelete && (err != nil || fi.Size() != 4):
				t.Errorf("truncated %s: %v, %v, want the 4 bytes a DELETE could not remove",
					name, fi, err)
			}
		})
	}
}

// TestFlatHttpConcurrentPushes pushes several tags at once and checks the
// refset.json the file server ends with.
func TestFlatHttpConcurrentPushes(t *testing.T) {
	const pushers = 8

	dir := t.TempDir()
	files := fileservertest.Start(t, dir)
	cfg, _ := newHttpStoreConfig(t, files, false)
	baseUrl, stop := startStoppable(t, cfg)

	var group errgroup.Group

	tags := make([]string, pushers)
	for i := range pushers {
		tags[i] = fmt.Sprintf("tag-%d", i)
		img := registrytest.NewImage(t, "concurrent-http-"+tags[i])

		group.Go(func() error {
			return pushImageErr(t.Context(), baseUrl, ubuntu, tags[i], img)
		})
	}

	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}

	stop()

	b, err := os.ReadFile(filepath.Join(dir, "refset.json"))
	if err != nil {
		t.Fatal(err)
	}

	var set ocidir.RefSet
	if err := json.Unmarshal(b, &set); err != nil {
		t.Fatalf("decode refset.json: %v", err)
	}

	for _, tag := range tags {
		if _, ok := set.Refs[ubuntu+":"+tag]; !ok {
			t.Errorf("refset.json has no %s:%s", ubuntu, tag)
		}
	}

	assertOnlyGetHeadPut(t, files.Requests())
	assertOnlyFlatFiles(t, dir)

	slices.Sort(tags)

	cfg, _ = newHttpStoreConfig(t, files, false)
	assertJsonList(t, startServerWith(t, cfg)+"/v2/"+ubuntu+"/tags/list", "tags", tags)
}

func logsContainAll(t *testing.T, rec *logRecorder, want []string) bool {
	t.Helper()

	for _, e := range rec.entries(t) {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}

		if !slices.ContainsFunc(
			want,
			func(w string) bool { return !bytes.Contains(b, []byte(w)) },
		) {
			return true
		}
	}

	return false
}

// pushImageErr pushes img as tag and reports failures as errors, because
// the helpers of registrytest stop the test and must run on its goroutine.
func pushImageErr(ctx context.Context, baseUrl, repo, tag string, img registrytest.Image) error {
	for _, blob := range [][]byte{img.Config, img.Layer} {
		if status, body := pushBlobErr(ctx, baseUrl, repo, blob); status != http.StatusCreated {
			return fmt.Errorf("push blob %s: status %d, body %s",
				registrytest.Digest(blob), status, body)
		}
	}

	status, body := sendBytes(ctx, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+tag,
		registrytest.MediaTypeImageManifest, img.Manifest)
	if status != http.StatusCreated {
		return fmt.Errorf("push manifest %s: status %d, body %s", tag, status, body)
	}

	return nil
}

// pushBlobErr uploads blob with a POST then PUT upload and returns the
// status and body of the PUT. A failed request reports status 0.
func pushBlobErr(ctx context.Context, baseUrl, repo string, blob []byte) (int, string) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, baseUrl+"/v2/"+repo+"/blobs/uploads/", nil,
	)
	if err != nil {
		return 0, err.Error()
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}

	_ = resp.Body.Close()

	location, err := resp.Location()
	if err != nil {
		return 0, fmt.Sprintf("POST upload: status %d: %v", resp.StatusCode, err)
	}

	q := location.Query()
	q.Set("digest", registrytest.Digest(blob))
	location.RawQuery = q.Encode()

	return sendBytes(ctx, http.MethodPut, location.String(), "application/octet-stream", blob)
}

func sendBytes(ctx context.Context, method, u, contentType string, body []byte) (int, string) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return 0, err.Error()
	}

	req.Header.Set("Content-Type", contentType)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err.Error()
	}

	return resp.StatusCode, strings.TrimSpace(string(b))
}
