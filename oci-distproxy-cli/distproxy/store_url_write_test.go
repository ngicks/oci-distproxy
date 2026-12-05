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

func TestServeUrlWrite(t *testing.T) {
	tmp := isolateTempDir(t)
	files := newWritableFileServer(t)

	cfg := DefaultConfig()
	cfg.Store.Url = files.URL + "/"
	cfg.Store.Layout = "flat"
	cfg.Store.UrlWrite = true

	baseUrl, stop := startServe(t, cfg)

	if stages := stageDirsIn(t, tmp); len(stages) != 1 {
		t.Errorf("stage directories while serving: %v, want one", stages)
	}

	resp, body := pushImage(t, baseUrl, testRepo, "v1")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	if stages := stageDirsIn(t, tmp); len(stages) != 0 {
		t.Errorf("stage directories after Serve returned: %v, want none", stages)
	}

	files.assertOnlyGetHeadPut(t)
	files.assertOnlyStoreFiles(t)

	cfg.Store.UrlWrite = false

	baseUrl, stop = startServe(t, cfg)

	resp, body = send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/v1", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest()) {
		t.Errorf("GET manifest from the read-only url store: status %d, body %s",
			resp.StatusCode, body)
	}

	assertNoWrites(t, baseUrl)

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}

	for _, r := range files.take() {
		if !strings.HasPrefix(r, http.MethodGet+" ") && !strings.HasPrefix(r, http.MethodHead+" ") {
			t.Errorf("the read-only url store sent %s", r)
		}
	}
}

func TestServeUrlWriteStageDir(t *testing.T) {
	tmp := isolateTempDir(t)
	files := newWritableFileServer(t)
	stage := filepath.Join(t.TempDir(), "stage")
	stale := filepath.Join(stage, ".uploads", "earlier", "data")
	kept := filepath.Join(stage, "kept")

	plant(t, stale, kept)

	cfg := DefaultConfig()
	cfg.Store.Url = files.URL + "/"
	cfg.Store.Layout = "flat"
	cfg.Store.UrlWrite = true
	cfg.Store.StageDir = stage

	baseUrl, stop := startServe(t, cfg)

	if _, err := os.Stat(filepath.Dir(stale)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("upload of an earlier run while serving: %v, want it removed", err)
	}

	resp, body := pushImage(t, baseUrl, testRepo, "v1")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	// The registry creates the upload directories of the push below the
	// configured directory, and no file of them reached the file server.
	if fi, err := os.Stat(filepath.Join(stage, ".uploads")); err != nil || !fi.IsDir() {
		t.Errorf("uploads directory of the push in the stage directory: %v", err)
	}

	if _, err := os.Stat(kept); err != nil {
		t.Errorf("file of the stage directory outside .uploads: %v, want it kept", err)
	}

	if stages := stageDirsIn(t, tmp); len(stages) != 0 {
		t.Errorf("stage directories below TMPDIR: %v, want none with --stage-dir", stages)
	}

	files.assertOnlyGetHeadPut(t)
	files.assertOnlyStoreFiles(t)
}

func TestServeUrlWriteReadOnly(t *testing.T) {
	tmp := isolateTempDir(t)
	files := newWritableFileServer(t)
	stage := filepath.Join(t.TempDir(), "stage")
	planted := filepath.Join(stage, ".uploads", "earlier", "data")

	plant(t, planted)

	for _, stageDir := range []string{"", stage} {
		cfg := DefaultConfig()
		cfg.Store.Url = files.URL + "/"
		cfg.Store.Layout = "flat"
		cfg.Store.UrlWrite = true
		cfg.Store.StageDir = stageDir
		cfg.Serve.ReadOnly = true

		baseUrl, stop := startServe(t, cfg)

		if stages := stageDirsIn(t, tmp); len(stages) != 0 {
			t.Errorf("stage directories of a read-only server: %v, want none", stages)
		}

		assertNoWrites(t, baseUrl)

		if err := stop(); err != nil {
			t.Errorf("Serve after cancel: %v", err)
		}
	}

	if _, err := os.Stat(planted); err != nil {
		t.Errorf("upload in the stage directory of a read-only server: %v, want it kept", err)
	}

	for _, r := range files.take() {
		if strings.HasPrefix(r, http.MethodPut+" ") {
			t.Errorf("the read-only server sent %s", r)
		}
	}
}

func TestServeUrlWriteInvalid(t *testing.T) {
	for _, tc := range []struct {
		name    string
		store   StoreConfig
		wantErr []string
	}{
		{
			name:    "url-write without url",
			store:   StoreConfig{UrlWrite: true, Layout: "flat"},
			wantErr: []string{"--url-write is set without --url"},
		},
		{
			name:    "url-write with dir",
			store:   StoreConfig{Dir: "d", UrlWrite: true, Layout: "flat"},
			wantErr: []string{"--url-write is set without --url"},
		},
		{
			name:    "stage-dir without url-write",
			store:   StoreConfig{Url: "http://127.0.0.1:1/", StageDir: "s", Layout: "flat"},
			wantErr: []string{"--stage-dir is set without --url-write"},
		},
		{
			name:    "modified-oci layout",
			store:   StoreConfig{Url: "http://127.0.0.1:1/", UrlWrite: true, Layout: "modified-oci"},
			wantErr: []string{"--url", `"flat"`, `"modified-oci"`, "--layout flat"},
		},
		{
			// The stage directory exists when the file server fails to
			// answer, so this checks the cleanup on an error of Serve.
			name:    "unreachable file server",
			store:   StoreConfig{Url: "http://127.0.0.1:1/store/", UrlWrite: true, Layout: "flat"},
			wantErr: []string{`store url "http://127.0.0.1:1/store/"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := isolateTempDir(t)

			cfg := DefaultConfig()
			cfg.Store = tc.store
			cfg.Serve.Addr = "127.0.0.1:0"

			err := Serve(testDeadline(t), cfg, io.Discard)
			if err == nil {
				t.Fatal("Serve = nil, want an error")
			}

			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}

			if stages := stageDirsIn(t, tmp); len(stages) != 0 {
				t.Errorf("stage directories after a failed Serve: %v, want none", stages)
			}
		})
	}
}

// isolateTempDir points os.TempDir at a new directory for the test and
// returns it, so that the test sees the stage directories it creates.
func isolateTempDir(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)

	return dir
}

func stageDirsIn(t *testing.T, dir string) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(dir, stageDirPattern))
	if err != nil {
		t.Fatal(err)
	}

	return matches
}

// plant writes a small file at each name, creating the parent directories.
func plant(t *testing.T, names ...string) {
	t.Helper()

	for _, name := range names {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(name, []byte("planted"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
