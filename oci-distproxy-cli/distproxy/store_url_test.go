package distproxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestServeUrl(t *testing.T) {
	dir := pushedStore(t, "flat")
	referrer := pushReferrer(t, dir)

	files := newRecordingFileServer(t, dir)

	cfg := DefaultConfig()
	cfg.Store.Url = files.URL + "/"
	cfg.Store.Layout = "flat"

	baseUrl, stop := startServe(t, cfg)

	manifestDigest := digest(testManifest())

	for _, ref := range []string{"v1", manifestDigest} {
		resp, body := send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/"+ref, "", nil)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest()) {
			t.Errorf("GET manifest %s: status %d, body %s", ref, resp.StatusCode, body)
		}
	}

	blobUrl := baseUrl + "/v2/" + testRepo + "/blobs/" + digest(testLayer)

	resp, body := send(t, http.MethodGet, blobUrl, "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testLayer) {
		t.Errorf("GET blob: status %d, body %q", resp.StatusCode, body)
	}

	resp, body = sendRange(t, blobUrl, "bytes=2-")
	if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, testLayer[2:]) {
		t.Errorf("GET blob bytes=2-: status %d, body %q", resp.StatusCode, body)
	}

	for url, want := range map[string]string{
		baseUrl + "/v2/_catalog":                                     testRepo,
		baseUrl + "/v2/" + testRepo + "/tags/list":                   `"v1"`,
		baseUrl + "/v2/" + testRepo + "/referrers/" + manifestDigest: referrer,
	} {
		resp, body := send(t, http.MethodGet, url, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("GET %s: status %d, body %s, want %s in it", url, resp.StatusCode, body, want)
		}
	}

	assertNoWrites(t, baseUrl)

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}

	files.assertOnlyStoreFiles(t)
}

func TestServeUrlInvalid(t *testing.T) {
	for _, tc := range []struct {
		name    string
		store   StoreConfig
		wantErr []string
	}{
		{
			name:    "registry layout",
			store:   StoreConfig{Url: "http://127.0.0.1:1/", Layout: "registry"},
			wantErr: []string{"--url", `"flat"`, "--layout flat"},
		},
		{
			name:    "scheme",
			store:   StoreConfig{Url: "ftp://u:secret@127.0.0.1/", Layout: "flat"},
			wantErr: []string{`"ftp"`, "http or https"},
		},
		{
			name:    "parse",
			store:   StoreConfig{Url: "http://u:secret@[::1/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "unreachable",
			store:   StoreConfig{Url: "http://u:secret@127.0.0.1:1/store/", Layout: "flat"},
			wantErr: []string{`store url "http://127.0.0.1:1/store/"`},
		},
		{
			name:    "no host",
			store:   StoreConfig{Url: "http:///store/", Layout: "flat"},
			wantErr: []string{"no host"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store = tc.store
			cfg.Serve.Addr = "127.0.0.1:0"

			err := Serve(testDeadline(t), cfg, io.Discard)
			if err == nil {
				t.Fatal("Serve = nil, want an error")
			}

			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "u:") {
				t.Errorf("error %q shows the user info of the url", err)
			}

			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}
		})
	}
}

// pushReferrer serves the flat store dir again, pushes a manifest whose
// subject is the test manifest and returns its digest.
func pushReferrer(t *testing.T, dir string) string {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = "flat"

	baseUrl, stop := startServe(t, cfg)

	m := testReferrerManifest()

	resp, body := send(
		t,
		http.MethodPut,
		baseUrl+"/v2/"+testRepo+"/manifests/"+digest(m),
		mediaTypeImageManifest,
		m,
	)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT referrer: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	return digest(m)
}

func testReferrerManifest() []byte {
	return fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,"artifactType":"application/example",`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}],`+
			`"subject":{"mediaType":%q,"digest":%q,"size":%d}}`,
		mediaTypeImageManifest,
		digest(testConfig), len(testConfig),
		digest(testLayer), len(testLayer),
		mediaTypeImageManifest, digest(testManifest()), len(testManifest()),
	)
}

// assertNoWrites checks that a read-only server rejects a manifest push and
// a blob upload.
func assertNoWrites(t *testing.T, baseUrl string) {
	t.Helper()

	resp, body := send(
		t,
		http.MethodPut,
		baseUrl+"/v2/"+testRepo+"/manifests/v2",
		mediaTypeImageManifest,
		testManifest(),
	)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	resp, body = send(t, http.MethodPost, baseUrl+"/v2/"+testRepo+"/blobs/uploads/", "", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST upload: status %d, body %s", resp.StatusCode, body)
	}
}

func sendRange(t *testing.T, url, rangeHeader string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Range", rangeHeader)

	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: read body: %v", url, err)
	}

	return resp, body
}

// recordingFileServer serves a directory like a plain static file server
// without directory listings and records every request.
type recordingFileServer struct {
	*httptest.Server

	mu       sync.Mutex
	requests []string
}

func newRecordingFileServer(t *testing.T, dir string) *recordingFileServer {
	t.Helper()

	s := &recordingFileServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)
		s.mu.Unlock()

		name := filepath.Join(dir, filepath.FromSlash(r.URL.Path))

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
	}))
	t.Cleanup(s.Close)

	return s
}

var blobFilePath = regexp.MustCompile(`^/sha256_[0-9a-f]{64}$`)

// assertOnlyStoreFiles checks that the server asked for refset.json once,
// for the markers of the layout detection, and otherwise for blob files only.
func (s *recordingFileServer) assertOnlyStoreFiles(t *testing.T) {
	t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	var refSetGets int

	detection := []string{
		"HEAD /docker/registry/v2",
		"HEAD /refs",
		"HEAD /blobs",
		"HEAD /refset.json",
	}

	for _, r := range s.requests {
		method, path, _ := strings.Cut(r, " ")

		switch {
		case r == "GET /refset.json":
			refSetGets++
		case slices.Contains(detection, r):
		case (method == http.MethodGet || method == http.MethodHead) && blobFilePath.MatchString(path):
		default:
			t.Errorf("unexpected request to the file server: %s", r)
		}
	}

	if refSetGets != 1 {
		t.Errorf("GET /refset.json %d times, want 1; requests: %v", refSetGets, s.requests)
	}

	for _, d := range detection {
		if n := countOf(s.requests, d); n != 1 {
			t.Errorf("%s %d times, want 1", d, n)
		}
	}
}

func countOf(s []string, v string) int {
	var n int

	for _, e := range s {
		if e == v {
			n++
		}
	}

	return n
}
