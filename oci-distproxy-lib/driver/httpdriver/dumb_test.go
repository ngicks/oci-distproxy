package httpdriver_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// newDumbServer serves files without Range support, without Content-Length and
// without Last-Modified. Flushing before the body forces chunked encoding.
func newDumbServer(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}

		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()

		if r.Method == http.MethodGet {
			_, _ = w.Write(content)
		}
	}))
	t.Cleanup(srv.Close)

	for name := range files {
		for _, method := range []string{http.MethodHead, http.MethodGet} {
			req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+name, nil)
			if err != nil {
				t.Fatal(err)
			}

			req.Header.Set("Range", "bytes=1-")

			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}

			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusOK || resp.ContentLength != -1 {
				t.Fatalf("dumb server %s %s: got status %d length %d, want 200 and -1",
					method, name, resp.StatusCode, resp.ContentLength)
			}
		}
	}

	return srv
}

func TestDumbServerReader(t *testing.T) {
	srv := newDumbServer(t, map[string][]byte{blobName: blobContent})
	d := newDriver(t, srv.URL, srv.Client())

	for _, offset := range []int64{0, 4, 9, 10, 15} {
		r, err := d.Reader(t.Context(), blobName, offset)
		if err != nil {
			t.Fatalf("Reader(%d): %v", offset, err)
		}

		want := blobContent[min(offset, int64(len(blobContent))):]
		if got := readAll(t, r); !bytes.Equal(got, want) {
			t.Errorf("Reader(%d): got %q, want %q", offset, got, want)
		}
	}
}

// TestRangeIgnoringServerWithLength covers servers such as python3 -m
// http.server, which ignore Range but send Content-Length.
func TestRangeIgnoringServerWithLength(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(blobContent)
	}))
	t.Cleanup(srv.Close)

	d := newDriver(t, srv.URL, srv.Client())

	for _, offset := range []int64{4, 10, 15} {
		r, err := d.Reader(t.Context(), blobName, offset)
		if err != nil {
			t.Fatalf("Reader(%d): %v", offset, err)
		}

		want := blobContent[min(offset, int64(len(blobContent))):]
		if got := readAll(t, r); !bytes.Equal(got, want) {
			t.Errorf("Reader(%d): got %q, want %q", offset, got, want)
		}
	}
}

func TestDumbServerStat(t *testing.T) {
	srv := newDumbServer(t, map[string][]byte{blobName: blobContent, "/empty": nil})
	d := newDriver(t, srv.URL, srv.Client())

	fi, err := d.Stat(t.Context(), blobName)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	if fi.Size() != int64(len(blobContent)) {
		t.Errorf("Stat: got size %d, want %d", fi.Size(), len(blobContent))
	}

	if !fi.ModTime().Equal(time.Time{}) {
		t.Errorf("Stat: got mod time %v, want zero", fi.ModTime())
	}

	fi, err = d.Stat(t.Context(), "/empty")
	if err != nil || fi.Size() != 0 {
		t.Errorf("Stat empty: got %v, %v", fi, err)
	}
}

func TestStatWithoutContentLengthUsesContentRange(t *testing.T) {
	var (
		mu     sync.Mutex
		ranges []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()

			return
		}

		mu.Lock()

		ranges = append(ranges, r.Header.Get("Range"))

		mu.Unlock()

		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(blobContent))
	}))
	t.Cleanup(srv.Close)

	d := newDriver(t, srv.URL, srv.Client())

	fi, err := d.Stat(t.Context(), blobName)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	if fi.Size() != int64(len(blobContent)) {
		t.Errorf("Stat: got size %d, want %d", fi.Size(), len(blobContent))
	}

	mu.Lock()
	defer mu.Unlock()

	if len(ranges) != 1 || ranges[0] != "bytes=0-0" {
		t.Errorf("Stat: got GET ranges %q, want [bytes=0-0]", ranges)
	}
}
