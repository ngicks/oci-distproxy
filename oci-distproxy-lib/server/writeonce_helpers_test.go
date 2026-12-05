package server_test

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

type missingTags struct{}

func (missingTags) ResolveTag(context.Context, string, string) (digest.Digest, bool, error) {
	return "", false, nil
}

type fileState struct {
	info    fs.FileInfo
	content []byte
}

// snapshot records every regular file under dir by slash-separated relative
// path. Upload directories hold scratch data that write-once leaves alone,
// so they are skipped: _uploads of the registry layout and .uploads of the
// export layouts.
func snapshot(t *testing.T, dir string) map[string]fileState {
	t.Helper()

	out := map[string]fileState{}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			if d.Name() == "_uploads" || d.Name() == ".uploads" {
				return filepath.SkipDir
			}

			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		out[filepath.ToSlash(rel)] = fileState{info: info, content: content}

		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}

	return out
}

func assertTag(t *testing.T, baseUrl, repo, tag, want string) {
	t.Helper()

	resp, body := registrytest.GetManifest(t, baseUrl, repo, tag)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s:%s: status %d, body %s", repo, tag, resp.StatusCode, body)
	}

	if got := resp.Header.Get("Docker-Content-Digest"); got != want {
		t.Errorf("%s:%s resolves to %s, want %s", repo, tag, got, want)
	}
}

func revisionLink(repo, dgst string) string {
	return slashPath(
		"docker/registry/v2/repositories",
		repo,
		"_manifests/revisions/sha256",
		encoded(dgst),
		"link",
	)
}

func layerLink(repo, dgst string) string {
	return slashPath(
		"docker/registry/v2/repositories",
		repo,
		"_layers/sha256",
		encoded(dgst),
		"link",
	)
}

func slashPath(elem ...string) string {
	return strings.Join(elem, "/")
}

// backdate sets the modification time of every file under dir far into the
// past, so that any later rewrite shows up as a changed modification time
// regardless of the clock granularity of the file system.
func backdate(t *testing.T, dir string) {
	t.Helper()

	past := time.Unix(0, 0)

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		return os.Chtimes(p, past, past)
	})
	if err != nil {
		t.Fatalf("backdate %s: %v", dir, err)
	}
}

type errorsJson struct {
	Errors []errorJson `json:"errors"`
}

type errorJson struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
