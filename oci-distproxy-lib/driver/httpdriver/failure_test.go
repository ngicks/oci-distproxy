package httpdriver_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
)

// contentCap mirrors the GetContent limit of the driver.
const contentCap = 64 << 20

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestStatusErrors(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
		}))
		t.Cleanup(srv.Close)

		d := newDriver(t, srv.URL+"/store/", srv.Client())

		_, getErr := d.GetContent(t.Context(), blobName)
		_, readErr := d.Reader(t.Context(), blobName, 3)
		_, statErr := d.Stat(t.Context(), blobName)

		for op, err := range map[string]error{"get": getErr, "read": readErr, "stat": statErr} {
			if _, notFound := errors.AsType[storagedriver.PathNotFoundError](err); err == nil ||
				notFound {
				t.Errorf("%d %s: got %v, want a non-NotFound error", code, op, err)
				continue
			}

			msg := err.Error()
			if !strings.Contains(msg, strconv.Itoa(code)) ||
				!strings.Contains(msg, "/store"+blobName) {
				t.Errorf("%d %s: error %q does not name the status and the URL path", code, op, msg)
			}
		}
	}
}

func TestGoneIsNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	t.Cleanup(srv.Close)

	_, err := newDriver(t, srv.URL, srv.Client()).GetContent(t.Context(), blobName)
	assertNotFound(t, err, blobName)
}

func TestCredentialsAreRedacted(t *testing.T) {
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(forbidden.Close)

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for _, srvUrl := range []string{forbidden.URL, closed.URL} {
		rawUrl := strings.Replace(srvUrl, "://", "://alice:s3cr3t@", 1) + "/store/?sig=sigvalue"
		d := newDriver(t, rawUrl, nil)

		_, getErr := d.GetContent(t.Context(), blobName)
		_, statErr := d.Stat(t.Context(), blobName)

		for _, err := range []error{getErr, statErr} {
			if err == nil {
				t.Fatalf("%s: got nil error", srvUrl)
			}

			for _, secret := range []string{"alice", "s3cr3t", "sigvalue"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q leaks %q", err, secret)
				}
			}
		}
	}
}

func TestUnparsableBaseIsRedacted(t *testing.T) {
	base := &url.URL{
		Scheme:   "http",
		Host:     "bad host",
		User:     url.UserPassword("alice", "s3cr3t"),
		RawQuery: "sig=sigvalue",
	}

	_, err := httpdriver.New(base, nil).GetContent(t.Context(), blobName)
	if err == nil || !strings.Contains(err.Error(), "invalid URL") {
		t.Fatalf("got %v, want a URL parse error", err)
	}

	for _, secret := range []string{"alice", "s3cr3t", "sigvalue"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error %q leaks %q", err, secret)
		}
	}
}

func TestReaderRejectsMismatchedContentRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(blobContent)
	}))
	t.Cleanup(srv.Close)

	_, err := newDriver(t, srv.URL, srv.Client()).Reader(t.Context(), blobName, 4)
	if err == nil || !strings.Contains(err.Error(), "want offset 4") {
		t.Errorf("got %v, want a Content-Range mismatch error", err)
	}
}

func TestGetContentCap(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if chunked {
				w.(http.Flusher).Flush()
			} else {
				w.Header().Set("Content-Length", strconv.Itoa(contentCap+1))
			}

			_, _ = io.Copy(w, io.LimitReader(zeros{}, contentCap+1))
		}))
		t.Cleanup(srv.Close)

		_, err := newDriver(t, srv.URL, srv.Client()).GetContent(t.Context(), "/big")
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("chunked=%t: got %v, want a size error", chunked, err)
		}
	}
}

func TestReaderCancelMidBody(t *testing.T) {
	release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(blobContent)
		w.(http.Flusher).Flush()

		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	// Cleanups run in reverse order, so the handler is released before
	// srv.Close waits for it.
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	r, err := newDriver(t, srv.URL, srv.Client()).Reader(ctx, blobName, 0)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	defer func() { _ = r.Close() }()

	buf := make([]byte, len(blobContent))
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}

	cancel()

	if _, err := r.Read(buf); !errors.Is(err, context.Canceled) {
		t.Errorf("Read after cancel: got %v, want context.Canceled", err)
	}
}

func TestConcurrentReads(t *testing.T) {
	srv := newStaticServer(t)
	d := newDriver(t, srv.URL+"/store/", nil)

	var g errgroup.Group

	for i := range 32 {
		g.Go(func() error {
			offset := int64(i % (len(blobContent) + 1))

			r, err := d.Reader(t.Context(), blobName, offset)
			if err != nil {
				return err
			}
			defer func() { _ = r.Close() }()

			got, err := io.ReadAll(r)
			if err != nil {
				return err
			}

			if !bytes.Equal(got, blobContent[offset:]) {
				return errors.New("Reader returned wrong bytes")
			}

			if _, err := d.Stat(t.Context(), blobName); err != nil {
				return err
			}

			_, err = d.GetContent(t.Context(), "/refset.json")

			return err
		})
	}

	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
}
