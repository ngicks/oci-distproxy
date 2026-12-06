package distproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// writableFileServer serves a directory like a plain static file server that
// also stores PUT bodies, and records every request as "METHOD /path".
//
// A PUT body goes to a temporary file outside the served directory and is
// renamed into place when complete, so the directory never shows a partial
// file.
type writableFileServer struct {
	*httptest.Server

	dir string

	mu       sync.Mutex
	requests []string
}

func newWritableFileServer(t *testing.T) *writableFileServer {
	t.Helper()

	root := t.TempDir()
	s := &writableFileServer{dir: filepath.Join(root, "fs")}
	tmp := filepath.Join(root, "tmp")

	for _, d := range []string{s.dir, tmp} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)
		s.mu.Unlock()

		name := filepath.Join(s.dir, filepath.FromSlash(r.URL.Path))

		switch r.Method {
		case http.MethodGet, http.MethodHead:
			serveFile(w, r, name)
		case http.MethodPut:
			if err := storeFile(tmp, name, r.Body); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}

			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(s.Close)

	return s
}

func serveFile(w http.ResponseWriter, r *http.Request, name string) {
	f, err := os.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() || strings.HasSuffix(r.URL.Path, "/") {
		http.NotFound(w, r)
		return
	}

	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func storeFile(tmpDir, name string, body io.Reader) error {
	f, err := os.CreateTemp(tmpDir, "put-*")
	if err != nil {
		return err
	}

	_, err = io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err == nil {
		err = os.MkdirAll(filepath.Dir(name), 0o755)
	}

	if err == nil {
		err = os.Rename(f.Name(), name)
	}

	if err != nil {
		_ = os.Remove(f.Name())
	}

	return err
}

func (s *writableFileServer) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	reqs := s.requests
	s.requests = nil

	return reqs
}

// assertOnlyGetHeadPut checks that the file server saw nothing but GET,
// HEAD and PUT, and that no upload in progress reached it.
func (s *writableFileServer) assertOnlyGetHeadPut(t *testing.T) {
	t.Helper()

	var puts int

	for _, r := range s.take() {
		method, path, _ := strings.Cut(r, " ")

		if !slices.Contains([]string{http.MethodGet, http.MethodHead, http.MethodPut}, method) {
			t.Errorf("request with method %s: %s", method, r)
		}

		if strings.Contains(path, ".uploads") {
			t.Errorf("request below .uploads: %s", r)
		}

		if method == http.MethodPut {
			puts++
		}
	}

	if puts == 0 {
		t.Error("the file server got no PUT")
	}
}

// assertOnlyStoreFiles checks that the served directory holds refset.json
// and blob files only.
func (s *writableFileServer) assertOnlyStoreFiles(t *testing.T) {
	t.Helper()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}

	var refSet, blobs int

	for _, e := range entries {
		switch {
		case e.Name() == "refset.json" && e.Type().IsRegular():
			refSet++
		case e.Type().IsRegular() && blobFilePath.MatchString("/"+e.Name()):
			blobs++
		default:
			t.Errorf("unexpected entry in the file server directory: %s", e.Name())
		}
	}

	if refSet != 1 || blobs == 0 {
		t.Errorf("file server directory holds %d refset.json and %d blobs, want 1 and some",
			refSet, blobs)
	}
}
