// Package fileservertest runs an HTTP file server over a directory for
// tests. The server knows only GET, HEAD and PUT on file names, which is
// what a writable flat store over HTTP may expect, and records every
// request.
package fileservertest

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Request is one request the server received.
type Request struct {
	Method string
	Path   string
}

// Server is a running file server over Dir.
type Server struct {
	// Url is the base url of Dir, without a trailing slash.
	Url string
	// Dir is the served directory.
	Dir string

	opts     options
	mu       sync.Mutex
	requests []Request
}

// Option configures a Server.
type Option func(*options)

// WithTruncate makes every PUT store only the first n bytes of its body
// while still answering 201. It stands for a server that writes in place
// and loses the end of a transfer.
func WithTruncate(n int64) Option {
	return func(o *options) { o.truncate = n }
}

// WithDelete makes the server accept DELETE of a file. Without it DELETE
// answers 405 like every other unknown method.
func WithDelete() Option {
	return func(o *options) { o.allowDelete = true }
}

// Start serves dir until the test ends.
func Start(t testing.TB, dir string, opts ...Option) *Server {
	t.Helper()

	s := &Server{Dir: dir, opts: options{truncate: -1}}
	for _, opt := range opts {
		opt(&s.opts)
	}

	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)

	s.Url = srv.URL

	return s
}

// Requests returns every request received so far, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]Request(nil), s.requests...)
}

// Reset forgets the recorded requests.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.requests = nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path})
	s.mu.Unlock()

	// A directory is never a file of the store, so a listing or a redirect
	// to one would only mislead the client.
	if strings.HasSuffix(r.URL.Path, "/") {
		http.NotFound(w, r)
		return
	}

	name := filepath.Join(s.Dir, filepath.FromSlash(path.Clean("/"+r.URL.Path)))

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveFile(w, r, name)
	case http.MethodPut:
		s.put(w, r, name)
	case http.MethodDelete:
		if !s.opts.allowDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		s.delete(w, r, name)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type options struct {
	truncate    int64
	allowDelete bool
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	f, err := os.Open(name)
	if err != nil {
		writeFsError(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		writeFsError(w, r, err)
		return
	}

	if fi.IsDir() {
		http.NotFound(w, r)
		return
	}

	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// put writes the body to a temporary file in the target directory and
// renames it over the target, so readers see the old or the new file
// whole.
func (s *Server) put(w http.ResponseWriter, r *http.Request, name string) {
	if fi, err := os.Stat(name); err == nil && fi.IsDir() {
		w.WriteHeader(http.StatusConflict)
		return
	}

	f, err := os.CreateTemp(filepath.Dir(name), ".put-*")
	if err != nil {
		writeFsError(w, r, err)
		return
	}

	temp := f.Name()

	var body io.Reader = r.Body
	if s.opts.truncate >= 0 {
		body = io.LimitReader(r.Body, s.opts.truncate)
	}

	_, err = io.Copy(f, body)
	if err == nil {
		// The client would race a broken pipe against the answer if the
		// rest of a truncated body stayed unread.
		_, err = io.Copy(io.Discard, r.Body)
	}

	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(temp, name)
	}

	if err != nil {
		_ = os.Remove(temp)

		w.WriteHeader(http.StatusInternalServerError)

		return
	}

	w.WriteHeader(http.StatusCreated)
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request, name string) {
	if fi, err := os.Stat(name); err == nil && fi.IsDir() {
		w.WriteHeader(http.StatusConflict)
		return
	}

	if err := os.Remove(name); err != nil {
		writeFsError(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeFsError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}

	w.WriteHeader(http.StatusInternalServerError)
}
