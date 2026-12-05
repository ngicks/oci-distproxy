package httpdriver_test

import (
	"bytes"
	"cmp"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// memConfig shapes the answers of a memServer. A zero putStatus answers
// 201, a zero deleteStatus answers 405, and a positive truncate keeps only
// that many bytes of each PUT. With abort a PUT keeps what truncate leaves
// and drops the connection instead of answering.
type memConfig struct {
	putStatus    int
	deleteStatus int
	truncate     int
	abort        bool
}

type memRequest struct {
	method        string
	path          string
	contentLength int64
}

// memServer keeps PUT files in memory and serves them back with HEAD and
// GET.
type memServer struct {
	cfg      memConfig
	mu       sync.Mutex
	files    map[string][]byte
	requests []memRequest
}

func newMemServer(t *testing.T, cfg memConfig) (*httptest.Server, *memServer) {
	t.Helper()

	mem := &memServer{cfg: cfg, files: map[string][]byte{}}
	srv := httptest.NewServer(mem)
	t.Cleanup(srv.Close)

	return srv, mem
}

func (m *memServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.requests = append(m.requests, memRequest{r.Method, r.URL.EscapedPath(), r.ContentLength})

	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		if m.cfg.truncate > 0 && len(body) > m.cfg.truncate {
			body = body[:m.cfg.truncate]
		}

		m.files[r.URL.Path] = body

		if m.cfg.abort {
			panic(http.ErrAbortHandler)
		}

		w.WriteHeader(cmp.Or(m.cfg.putStatus, http.StatusCreated))
	case http.MethodDelete:
		status := cmp.Or(m.cfg.deleteStatus, http.StatusMethodNotAllowed)
		if status < 300 {
			delete(m.files, r.URL.Path)
		}

		w.WriteHeader(status)
	case http.MethodGet, http.MethodHead:
		content, ok := m.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}

		http.ServeContent(w, r, r.URL.Path, modTime, bytes.NewReader(content))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (m *memServer) file(p string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	b, ok := m.files[p]

	return b, ok
}

func (m *memServer) take() []memRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	reqs := m.requests
	m.requests = nil

	return reqs
}

func assertMemRequests(t *testing.T, got, want []memRequest) {
	t.Helper()

	if len(got) != len(want) {
		t.Errorf("requests %+v, want %+v", got, want)
		return
	}

	for i := range got {
		if got[i] != want[i] {
			t.Errorf("request %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}
