package httpdriver_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// TestWritePutFileCancelDeletesPartialFile cancels a PutFile after the
// server wrote the first bytes of the body in place. The cleanup must still
// reach the server after the context ended.
func TestWritePutFileCancelDeletesPartialFile(t *testing.T) {
	const kept = 4

	var (
		mu       sync.Mutex
		partial  []byte
		methods  []string
		received = make(chan struct{})
		// The server notices a closed connection only after the body was
		// read in full, so the handler waits for the test instead.
		release = make(chan struct{})
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()

		methods = append(methods, r.Method)

		mu.Unlock()

		switch r.Method {
		case http.MethodPut:
			buf := make([]byte, kept)
			if _, err := io.ReadFull(r.Body, buf); err != nil {
				t.Errorf("read the first bytes: %v", err)
				return
			}

			mu.Lock()
			partial = buf
			mu.Unlock()

			close(received)
			<-release
		case http.MethodHead:
			mu.Lock()
			defer mu.Unlock()

			if partial == nil {
				http.NotFound(w, r)
				return
			}

			http.ServeContent(w, r, "", modTime, bytes.NewReader(partial))
		case http.MethodDelete:
			mu.Lock()
			partial = nil
			mu.Unlock()

			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	body, feed := io.Pipe()
	defer func() { _ = feed.Close() }()

	// PutFile hides the body from the transport behind io.NopCloser, so the
	// transport cannot close the pipe on cancel. A local file, the body of
	// a real PutFile, never blocks a read for long, and the pipe ends with
	// the context in the same way.
	go func() {
		_, _ = feed.Write(blobContent[:kept])

		<-ctx.Done()
		_ = feed.CloseWithError(ctx.Err())
	}()

	d := newWriteDriver(t, srv.URL)
	done := make(chan error, 1)

	go func() { done <- d.PutFile(ctx, blobName, body, int64(len(blobContent))) }()

	select {
	case <-received:
	case err := <-done:
		t.Fatalf("PutFile returned before the server kept the first bytes: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not receive the first bytes")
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

	mu.Lock()
	defer mu.Unlock()

	want := []string{http.MethodPut, http.MethodHead, http.MethodDelete}
	if !slices.Equal(methods, want) {
		t.Errorf("requests %v, want %v", methods, want)
	}

	if partial != nil {
		t.Errorf("partial file %q kept", partial)
	}
}
