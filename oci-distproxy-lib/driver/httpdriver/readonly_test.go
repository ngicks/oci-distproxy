package httpdriver_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

type recordedRequest struct {
	method   string
	path     string
	query    string
	user     string
	password string
}

type recorder struct {
	mu       sync.Mutex
	requests []recordedRequest
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, password, _ := r.BasicAuth()

	rec.mu.Lock()
	rec.requests = append(rec.requests, recordedRequest{
		method:   r.Method,
		path:     r.URL.EscapedPath(),
		query:    r.URL.RawQuery,
		user:     user,
		password: password,
	})
	rec.mu.Unlock()

	_, _ = w.Write([]byte("x"))
}

func (rec *recorder) take() []recordedRequest {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	reqs := rec.requests
	rec.requests = nil

	return reqs
}

func newRecordingServer(t *testing.T) (*httptest.Server, *recorder) {
	t.Helper()

	rec := &recorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)

	return srv, rec
}

func TestWritesFailWithoutRequest(t *testing.T) {
	srv, rec := newRecordingServer(t)
	d := newDriver(t, srv.URL, srv.Client())
	ctx := t.Context()

	_, writerErr := d.Writer(ctx, "/a/b", true)
	errs := map[string]error{
		"put":    d.PutContent(ctx, "/a/b", []byte("x")),
		"writer": writerErr,
		"move":   d.Move(ctx, "/a/b", "/a/c"),
		"delete": d.Delete(ctx, "/a/b"),
	}

	for op, err := range errs {
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("%s: got %v, want errors.ErrUnsupported", op, err)
		}

		if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
			t.Errorf("%s: got PathNotFoundError", op)
		}

		msg := err.Error()
		if !strings.Contains(msg, "read-only") || !strings.Contains(msg, op) ||
			!strings.Contains(msg, `"/a/b"`) {
			t.Errorf("%s: error %q does not name read-only, the operation and the path", op, msg)
		}
	}

	if reqs := rec.take(); len(reqs) != 0 {
		t.Errorf("writes sent requests: %+v", reqs)
	}
}

func TestListWalkUnsupportedWithoutRequest(t *testing.T) {
	srv, rec := newRecordingServer(t)
	d := newDriver(t, srv.URL, srv.Client())

	_, listErr := d.List(t.Context(), "/")
	if _, ok := errors.AsType[storagedriver.ErrUnsupportedMethod](listErr); !ok {
		t.Errorf("List: got %v, want ErrUnsupportedMethod", listErr)
	}

	walkErr := d.Walk(t.Context(), "/", func(storagedriver.FileInfo) error { return nil })
	if unsupported, ok := errors.AsType[storagedriver.ErrUnsupportedMethod](walkErr); !ok ||
		unsupported.DriverName != "http" {
		t.Errorf("Walk: got %v, want ErrUnsupportedMethod from http", walkErr)
	}

	redirect, err := d.RedirectURL(httptest.NewRequest(http.MethodGet, "/", nil), blobName)
	if redirect != "" || err != nil {
		t.Errorf("RedirectURL: got %q, %v", redirect, err)
	}

	if reqs := rec.take(); len(reqs) != 0 {
		t.Errorf("List, Walk and RedirectURL sent requests: %+v", reqs)
	}
}

func TestRequestPaths(t *testing.T) {
	srv, rec := newRecordingServer(t)

	cases := []struct {
		base string
		want string
	}{
		{"", "/refset.json"},
		{"/", "/refset.json"},
		{"/a/b", "/a/b/refset.json"},
		{"/a/b/", "/a/b/refset.json"},
		{"/my%20store/", "/my%20store/refset.json"},
		{"/a%2Fb/", "/a%2Fb/refset.json"},
		{"/ストア/", "/%E3%82%B9%E3%83%88%E3%82%A2/refset.json"},
	}
	for _, tc := range cases {
		d := newDriver(t, srv.URL+tc.base, srv.Client())

		if _, err := d.GetContent(t.Context(), "/refset.json"); err != nil {
			t.Fatalf("base %q: GetContent: %v", tc.base, err)
		}

		reqs := rec.take()
		if len(reqs) != 1 || reqs[0].method != http.MethodGet || reqs[0].path != tc.want {
			t.Errorf("base %q: got requests %+v, want GET %s", tc.base, reqs, tc.want)
		}
	}
}

func TestQueryAndUserInfoAreSent(t *testing.T) {
	srv, rec := newRecordingServer(t)
	d := newDriver(
		t,
		strings.Replace(srv.URL, "://", "://alice:s3cr3t@", 1)+"/store/?sig=abc#frag",
		srv.Client(),
	)

	if _, err := d.Stat(t.Context(), blobName); err != nil {
		t.Fatalf("Stat: %v", err)
	}

	reqs := rec.take()
	want := recordedRequest{
		method:   http.MethodHead,
		path:     "/store" + blobName,
		query:    "sig=abc",
		user:     "alice",
		password: "s3cr3t",
	}

	if len(reqs) != 1 || reqs[0] != want {
		t.Errorf("got requests %+v, want %+v", reqs, want)
	}
}

func TestDotSegmentsRejectedWithoutRequest(t *testing.T) {
	srv, rec := newRecordingServer(t)
	d := newDriver(t, srv.URL+"/store/", srv.Client())

	for _, p := range []string{"/../secret", "/a/./b", "/a/.."} {
		_, getErr := d.GetContent(t.Context(), p)
		if !isInvalidPath(getErr) {
			t.Errorf("GetContent(%q): got %v, want InvalidPathError", p, getErr)
		}

		_, readErr := d.Reader(t.Context(), p, 0)
		if !isInvalidPath(readErr) {
			t.Errorf("Reader(%q): got %v, want InvalidPathError", p, readErr)
		}

		if _, err := d.Stat(t.Context(), p); !isInvalidPath(err) {
			t.Errorf("Stat(%q): got %v, want InvalidPathError", p, err)
		}
	}

	if reqs := rec.take(); len(reqs) != 0 {
		t.Errorf("dot segments sent requests: %+v", reqs)
	}
}

func isInvalidPath(err error) bool {
	_, ok := errors.AsType[storagedriver.InvalidPathError](err)
	return ok
}
