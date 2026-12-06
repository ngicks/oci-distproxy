package distproxy

import (
	"bytes"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

// interruptPush uploads two blobs into otherRepo of the store in dir and no
// manifest. With planted it also leaves a file below .uploads.
func interruptPush(t *testing.T, dir, layout string, planted bool) {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = layout

	baseUrl, stop := startServe(t, cfg)
	pushBlob(t, baseUrl, otherRepo, interruptedConfig)
	pushBlob(t, baseUrl, otherRepo, interruptedLayer)

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	if planted {
		p := filepath.Join(dir, ".uploads", "x", "y", "data")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, plantedUpload, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func assertServesTestImage(t *testing.T, dir, layout string) {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = layout
	cfg.Serve.ReadOnly = true

	baseUrl, stop := startServe(t, cfg)

	resp, body := send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/v1", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest()) {
		t.Errorf("GET manifest after Prune: status %d, body %s", resp.StatusCode, body)
	}

	for _, b := range [][]byte{testConfig, testLayer} {
		resp, body := send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/blobs/"+digest(b), "", nil)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, b) {
			t.Errorf("GET blob %s after Prune: status %d", digest(b), resp.StatusCode)
		}
	}

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}
}

func sortedItems(items ...prune.Item) []prune.Item {
	slices.SortFunc(items, func(a, b prune.Item) int { return strings.Compare(a.Path, b.Path) })
	return items
}

// listTree returns the content of every file below dir by its slash path
// relative to dir, and an empty value for every directory with a trailing
// slash.
func listTree(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		if d.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}

		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		out[filepath.ToSlash(rel)] = string(b)

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}

	return out
}
