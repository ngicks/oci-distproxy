package fileservertest_test

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/fileservertest"
)

func TestServer(t *testing.T) {
	dir := t.TempDir()
	s := fileservertest.Start(t, dir)

	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		method string
		path   string
		body   string
		status int
		want   string
	}{
		{http.MethodPut, "/a", "hello", http.StatusCreated, ""},
		{http.MethodGet, "/a", "", http.StatusOK, "hello"},
		{http.MethodHead, "/a", "", http.StatusOK, ""},
		{http.MethodPut, "/a", "bye", http.StatusCreated, ""},
		{http.MethodGet, "/a", "", http.StatusOK, "bye"},
		{http.MethodGet, "/missing", "", http.StatusNotFound, ""},
		{http.MethodGet, "/sub", "", http.StatusNotFound, ""},
		{http.MethodGet, "/sub/", "", http.StatusNotFound, ""},
		{http.MethodGet, "/", "", http.StatusNotFound, ""},
		{http.MethodPut, "/sub", "x", http.StatusConflict, ""},
		{http.MethodDelete, "/a", "", http.StatusMethodNotAllowed, ""},
		{"MOVE", "/a", "", http.StatusMethodNotAllowed, ""},
	}

	for _, tc := range cases {
		status, body := do(t, tc.method, s.Url+tc.path, tc.body, "")
		if status != tc.status || body != tc.want {
			t.Errorf(
				"%s %s: %d %q, want %d %q",
				tc.method,
				tc.path,
				status,
				body,
				tc.status,
				tc.want,
			)
		}
	}

	if status, body := do(t, http.MethodGet, s.Url+"/a", "", "bytes=1-"); status !=
		http.StatusPartialContent || body != "ye" {
		t.Errorf("GET /a with Range: %d %q", status, body)
	}

	got := s.Requests()
	if len(got) != len(cases)+1 || got[0] != (fileservertest.Request{Method: "PUT", Path: "/a"}) {
		t.Errorf("requests %v", got)
	}

	entries, _ := os.ReadDir(dir)
	names := make([]string, 0, len(entries))

	for _, e := range entries {
		names = append(names, e.Name())
	}

	if !slices.Equal(names, []string{"a", "sub"}) {
		t.Errorf("directory holds %v, want no temporary files", names)
	}

	s.Reset()

	if got := s.Requests(); len(got) != 0 {
		t.Errorf("requests after Reset: %v", got)
	}
}

func TestServerOptions(t *testing.T) {
	dir := t.TempDir()
	s := fileservertest.Start(t, dir, fileservertest.WithTruncate(3), fileservertest.WithDelete())

	if status, _ := do(t, http.MethodPut, s.Url+"/a", "truncated", ""); status !=
		http.StatusCreated {
		t.Errorf("PUT: %d", status)
	}

	if b, err := os.ReadFile(
		filepath.Join(dir, "a"),
	); err != nil ||
		!bytes.Equal(b, []byte("tru")) {
		t.Errorf("stored %q, %v", b, err)
	}

	if status, _ := do(t, http.MethodDelete, s.Url+"/a", "", ""); status != http.StatusNoContent {
		t.Errorf("DELETE: %d", status)
	}

	if status, _ := do(t, http.MethodDelete, s.Url+"/a", "", ""); status != http.StatusNotFound {
		t.Errorf("second DELETE: %d", status)
	}
}

func do(t *testing.T, method, u, body, rangeHeader string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, u, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	if resp.StatusCode >= 300 {
		return resp.StatusCode, ""
	}

	return resp.StatusCode, string(b)
}
