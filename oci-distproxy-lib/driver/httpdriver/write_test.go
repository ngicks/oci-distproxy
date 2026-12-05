package httpdriver_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
)

func TestWritePutContentAndFile(t *testing.T) {
	srv, mem := newMemServer(t, memConfig{})
	d := newWriteDriver(t, srv.URL+"/store/")

	if err := d.PutContent(t.Context(), "/refset.json", refset); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	if err := d.PutFile(
		t.Context(), blobName, bytes.NewBufferString(string(blobContent)), int64(len(blobContent)),
	); err != nil {
		t.Fatalf("PutFile: %v", err)
	}

	if err := d.PutContent(t.Context(), "/sha256_empty", nil); err != nil {
		t.Fatalf("PutContent empty: %v", err)
	}

	for name, want := range map[string][]byte{
		"/store/refset.json":  refset,
		"/store" + blobName:   blobContent,
		"/store/sha256_empty": {},
	} {
		if got, ok := mem.file(name); !ok || !bytes.Equal(got, want) {
			t.Errorf("%s: stored %q (%v), want %q", name, got, ok, want)
		}
	}

	want := []memRequest{
		{http.MethodPut, "/store/refset.json", int64(len(refset))},
		{http.MethodHead, "/store/refset.json", 0},
		{http.MethodPut, "/store" + blobName, int64(len(blobContent))},
		{http.MethodHead, "/store" + blobName, 0},
		{http.MethodPut, "/store/sha256_empty", 0},
		{http.MethodHead, "/store/sha256_empty", 0},
	}
	assertMemRequests(t, mem.take(), want)
}

func TestWriteStatuses(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusCreated, http.StatusNoContent} {
		srv, _ := newMemServer(t, memConfig{putStatus: code})
		d := newWriteDriver(t, srv.URL)

		if err := d.PutContent(t.Context(), blobName, blobContent); err != nil {
			t.Errorf("PUT answered %d: %v", code, err)
		}
	}

	for _, code := range []int{
		http.StatusForbidden, http.StatusInternalServerError, http.StatusInsufficientStorage,
	} {
		srv, mem := newMemServer(t, memConfig{putStatus: code})
		d := newWriteDriver(t, srv.URL+"/store/")

		err := d.PutFile(t.Context(), blobName, bytes.NewReader(blobContent), 10)
		if err == nil || !strings.Contains(err.Error(), strconv.Itoa(code)) ||
			!strings.Contains(err.Error(), "PUT") ||
			!strings.Contains(err.Error(), "/store"+blobName) {
			t.Errorf("PUT answered %d: got %v, want an error naming PUT, the path and status",
				code, err)
		}

		if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
			t.Errorf("PUT answered %d: got PathNotFoundError", code)
		}

		assertMemRequests(t, mem.take(), []memRequest{
			{http.MethodPut, "/store" + blobName, 10},
			{http.MethodHead, "/store" + blobName, 0},
		})
	}
}

// TestWritePutFileFailureDeletesPartialFile covers a server that writes a
// PUT in place and fails it after part of the body arrived. The registry
// takes an existing blob file as a finished upload, so the partial file
// must not stay.
func TestWritePutFileFailureDeletesPartialFile(t *testing.T) {
	for name, cfg := range map[string]memConfig{
		"error status":       {truncate: 4, putStatus: http.StatusInternalServerError},
		"dropped connection": {truncate: 4, abort: true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg.deleteStatus = http.StatusNoContent
			srv, mem := newMemServer(t, cfg)
			d := newWriteDriver(t, srv.URL+"/store/")

			err := d.PutFile(t.Context(), blobName, bytes.NewReader(blobContent), 10)
			if err == nil {
				t.Fatal("PutFile succeeded on a failing server")
			}

			assertMemRequests(t, mem.take(), []memRequest{
				{http.MethodPut, "/store" + blobName, 10},
				{http.MethodHead, "/store" + blobName, 0},
				{http.MethodDelete, "/store" + blobName, 0},
			})

			if got, ok := mem.file("/store" + blobName); ok {
				t.Errorf("partial file %q kept", got)
			}
		})
	}
}

func TestWritePutContentFailureKeepsPartialFile(t *testing.T) {
	srv, mem := newMemServer(t, memConfig{
		truncate: 4, abort: true, deleteStatus: http.StatusNoContent,
	})
	d := newWriteDriver(t, srv.URL+"/store/")

	if err := d.PutContent(t.Context(), "/refset.json", refset); err == nil {
		t.Fatal("PutContent succeeded on a failing server")
	}

	assertMemRequests(t, mem.take(), []memRequest{
		{http.MethodPut, "/store/refset.json", int64(len(refset))},
	})
}

func TestWritePutFileSizeMismatchDeletesOnce(t *testing.T) {
	for _, deleteStatus := range []int{http.StatusNoContent, http.StatusMethodNotAllowed} {
		srv, mem := newMemServer(t, memConfig{truncate: 4, deleteStatus: deleteStatus})
		d := newWriteDriver(t, srv.URL+"/store/")

		err := d.PutFile(t.Context(), blobName, bytes.NewReader(blobContent), 10)
		if err == nil {
			t.Fatalf("DELETE answers %d: PutFile succeeded on a truncating server", deleteStatus)
		}

		msg := err.Error()
		if !strings.Contains(msg, blobName) || !strings.Contains(msg, "stored 4 bytes") ||
			!strings.Contains(msg, "sent 10 bytes") {
			t.Errorf("DELETE answers %d: error %q does not name the file and both sizes",
				deleteStatus, msg)
		}

		assertMemRequests(t, mem.take(), []memRequest{
			{http.MethodPut, "/store" + blobName, 10},
			{http.MethodHead, "/store" + blobName, 0},
			{http.MethodDelete, "/store" + blobName, 0},
		})

		_, kept := mem.file("/store" + blobName)
		if kept != (deleteStatus == http.StatusMethodNotAllowed) {
			t.Errorf("DELETE answers %d: truncated file kept %v", deleteStatus, kept)
		}
	}
}

func TestWritePutContentSizeMismatchKeepsFile(t *testing.T) {
	srv, mem := newMemServer(t, memConfig{truncate: 4, deleteStatus: http.StatusNoContent})
	d := newWriteDriver(t, srv.URL+"/store/")

	err := d.PutContent(t.Context(), "/refset.json", refset)
	if err == nil {
		t.Fatal("PutContent succeeded on a truncating server")
	}

	msg := err.Error()
	if !strings.Contains(msg, "/refset.json") || !strings.Contains(msg, "stored 4 bytes") ||
		!strings.Contains(msg, "sent "+strconv.Itoa(len(refset))+" bytes") {
		t.Errorf("error %q does not name the file and both sizes", msg)
	}

	assertMemRequests(t, mem.take(), []memRequest{
		{http.MethodPut, "/store/refset.json", int64(len(refset))},
		{http.MethodHead, "/store/refset.json", 0},
	})

	if got, ok := mem.file("/store/refset.json"); !ok || !bytes.Equal(got, refset[:4]) {
		t.Errorf("truncated file: stored %q (%v), want %q kept", got, ok, refset[:4])
	}
}

func TestWriteWithoutWithWriteSendsNoRequest(t *testing.T) {
	srv, rec := newRecordingServer(t)
	d := newDriver(t, srv.URL, srv.Client())

	err := d.PutFile(t.Context(), blobName, bytes.NewReader(blobContent), 10)
	if !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("PutFile: got %v, want a read-only error matching errors.ErrUnsupported", err)
	}

	if reqs := rec.take(); len(reqs) != 0 {
		t.Errorf("PutFile sent requests: %+v", reqs)
	}
}

func TestWriteModeKeepsOtherWritesUnsupported(t *testing.T) {
	srv, rec := newRecordingServer(t)
	d := newWriteDriver(t, srv.URL)
	ctx := t.Context()

	_, writerErr := d.Writer(ctx, "/a/b", false)
	_, listErr := d.List(ctx, "/")

	for op, err := range map[string]error{
		"writer": writerErr,
		"move":   d.Move(ctx, "/a/b", "/a/c"),
		"delete": d.Delete(ctx, "/a/b"),
	} {
		if !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), op) ||
			!strings.Contains(err.Error(), `"/a/b"`) {
			t.Errorf("%s: got %v, want errors.ErrUnsupported naming the operation and path",
				op, err)
		}
	}

	if _, ok := errors.AsType[storagedriver.ErrUnsupportedMethod](listErr); !ok {
		t.Errorf("List: got %v, want ErrUnsupportedMethod", listErr)
	}

	for _, p := range []string{"/../secret", "/a/./b", "relative"} {
		if err := d.PutContent(ctx, p, blobContent); !isInvalidPath(err) {
			t.Errorf("PutContent(%q): got %v, want InvalidPathError", p, err)
		}
	}

	if reqs := rec.take(); len(reqs) != 0 {
		t.Errorf("unsupported writes sent requests: %+v", reqs)
	}
}

func TestWriteCredentialsAreRedacted(t *testing.T) {
	for _, cfg := range []memConfig{{putStatus: http.StatusForbidden}, {truncate: 1}} {
		srv, _ := newMemServer(t, cfg)
		rawUrl := strings.Replace(srv.URL, "://", "://alice:s3cr3t@", 1) + "/store/?sig=sigvalue"
		d := newWriteDriver(t, rawUrl)

		err := d.PutContent(t.Context(), blobName, blobContent)
		if err == nil {
			t.Fatalf("%+v: PutContent succeeded", cfg)
		}

		for _, secret := range []string{"alice", "s3cr3t", "sigvalue"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%+v: error %q contains %q", cfg, err, secret)
			}
		}
	}
}

func TestWriteRedirectedPutFails(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/store/", http.RedirectHandler("/elsewhere", http.StatusFound))
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(blobContent)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	err := newWriteDriver(t, srv.URL+"/store/").PutContent(t.Context(), blobName, blobContent)
	if err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Errorf("got %v, want an error about the redirect", err)
	}
}

func newWriteDriver(t *testing.T, rawUrl string) *httpdriver.Driver {
	t.Helper()

	u, err := url.Parse(rawUrl)
	if err != nil {
		t.Fatal(err)
	}

	return httpdriver.New(u, nil, httpdriver.WithWrite())
}
