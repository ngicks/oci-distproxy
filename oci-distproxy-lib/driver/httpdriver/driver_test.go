package httpdriver_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
)

var (
	blobName    = "/sha256_" + strings.Repeat("ab", 32)
	blobContent = []byte("0123456789")
	refset      = []byte(`{"refs":[]}`)
	modTime     = time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
)

// newStaticServer serves a store directory under /store/ with http.FileServer,
// which supports HEAD, Range and Last-Modified.
func newStaticServer(t *testing.T) *httptest.Server {
	t.Helper()

	dir := t.TempDir()

	files := map[string][]byte{
		"refset.json":  refset,
		blobName[1:]:   blobContent,
		"sha256_empty": nil,
	}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}

		if err := os.Chtimes(p, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.StripPrefix("/store", http.FileServer(http.Dir(dir))))
	t.Cleanup(srv.Close)

	return srv
}

func newDriver(t *testing.T, rawUrl string, client *http.Client) *httpdriver.Driver {
	t.Helper()

	u, err := url.Parse(rawUrl)
	if err != nil {
		t.Fatal(err)
	}

	return httpdriver.New(u, client)
}

func assertNotFound(t *testing.T, err error, subPath string) {
	t.Helper()

	var notFound storagedriver.PathNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("got %v, want PathNotFoundError", err)
	}

	if notFound.Path != subPath || notFound.DriverName != "http" {
		t.Errorf("got %+v, want path %q and driver http", notFound, subPath)
	}
}

func readAll(t *testing.T, r io.ReadCloser) []byte {
	t.Helper()

	defer func() { _ = r.Close() }()

	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	return b
}

func TestFlatLayoutPathsPassPathRegexp(t *testing.T) {
	for _, p := range []string{"/refset.json", blobName, "/.uploads/abc/data"} {
		if !storagedriver.PathRegexp.MatchString(p) {
			t.Errorf("PathRegexp rejects %q", p)
		}
	}
}

func TestStaticGetContent(t *testing.T) {
	srv := newStaticServer(t)
	d := newDriver(t, srv.URL+"/store/", srv.Client())

	got, err := d.GetContent(t.Context(), "/refset.json")
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}

	if !bytes.Equal(got, refset) {
		t.Errorf("GetContent: got %q, want %q", got, refset)
	}

	_, err = d.GetContent(t.Context(), "/missing")
	assertNotFound(t, err, "/missing")
}

func TestStaticReader(t *testing.T) {
	srv := newStaticServer(t)
	d := newDriver(t, srv.URL+"/store", srv.Client())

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

	_, err := d.Reader(t.Context(), "/missing", 3)
	assertNotFound(t, err, "/missing")

	var invalid storagedriver.InvalidOffsetError
	if _, err := d.Reader(t.Context(), blobName, -1); !errors.As(err, &invalid) {
		t.Errorf("Reader(-1): got %v, want InvalidOffsetError", err)
	}
}

func TestStaticStat(t *testing.T) {
	srv := newStaticServer(t)
	d := newDriver(t, srv.URL+"/store/", srv.Client())

	fi, err := d.Stat(t.Context(), blobName)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	if fi.Path() != blobName || fi.Size() != int64(len(blobContent)) || fi.IsDir() {
		t.Errorf("Stat: got path %q size %d dir %t", fi.Path(), fi.Size(), fi.IsDir())
	}

	if !fi.ModTime().Equal(modTime) {
		t.Errorf("Stat: got mod time %v, want %v", fi.ModTime(), modTime)
	}

	fi, err = d.Stat(t.Context(), "/sha256_empty")
	if err != nil || fi.Size() != 0 {
		t.Errorf("Stat empty: got %v, %v", fi, err)
	}

	_, err = d.Stat(t.Context(), "/missing")
	assertNotFound(t, err, "/missing")
}

func TestStaticDirectoryRedirectIsNotFound(t *testing.T) {
	srv := newStaticServer(t)
	d := newDriver(t, srv.URL+"/store/", srv.Client())

	_, err := d.Stat(t.Context(), "/sub")
	assertNotFound(t, err, "/sub")

	_, err = d.GetContent(t.Context(), "/sub")
	assertNotFound(t, err, "/sub")

	_, err = d.Reader(t.Context(), "/sub", 0)
	assertNotFound(t, err, "/sub")
}

func TestFollowsFileRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/store/", http.RedirectHandler("/cdn/blob", http.StatusFound))
	mux.HandleFunc("/cdn/blob", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(blobContent)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	d := newDriver(t, srv.URL+"/store/", srv.Client())

	got, err := d.GetContent(t.Context(), blobName)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}

	if !bytes.Equal(got, blobContent) {
		t.Errorf("GetContent: got %q, want %q", got, blobContent)
	}
}
