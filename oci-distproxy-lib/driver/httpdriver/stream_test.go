package httpdriver_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestPutFileStreamsAndCancels declares a 3 GiB body. The server reads its
// first MiB and then stops reading. A driver that buffers the body would
// read far past the window before the first byte reaches the server, and
// windowReader fails it then.
func TestPutFileStreamsAndCancels(t *testing.T) {
	const (
		declared = 3 << 30
		consumed = 1 << 20
		// window covers the socket buffers and the buffered writer of the
		// transport, which hold what the server has not read yet.
		window = 64 << 20
	)

	received := make(chan struct{})
	// The server notices a closed connection only after the body was read
	// in full, so the handler waits for the test instead.
	release := make(chan struct{})
	defer close(release)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		if r.ContentLength != declared {
			t.Errorf("Content-Length %d, want %d", r.ContentLength, declared)
		}

		if _, err := io.CopyN(io.Discard, r.Body, consumed); err != nil {
			t.Errorf("read the first MiB: %v", err)
		}

		close(received)
		<-release
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	d := newWriteDriver(t, srv.URL)
	body := &windowReader{limit: window}
	done := make(chan error, 1)

	go func() {
		done <- d.PutFile(ctx, blobName, body, declared)
	}()

	select {
	case <-received:
	case err := <-done:
		t.Fatalf("PutFile returned before the server read the first MiB: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not receive the first MiB")
	}

	if n := body.read.Load(); n > window {
		t.Errorf("read %d bytes ahead of the server, want at most %d", n, window)
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("PutFile after cancel: got %v, want context.Canceled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("PutFile did not return after cancel")
	}
}

// windowReader yields zeros and fails once more than limit bytes were read.
type windowReader struct {
	limit int64
	read  atomic.Int64
}

func (r *windowReader) Read(p []byte) (int, error) {
	if r.read.Add(int64(len(p))) > r.limit {
		return 0, errors.New("windowReader: read past the window")
	}

	clear(p)

	return len(p), nil
}
