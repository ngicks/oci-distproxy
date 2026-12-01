package writeonce_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/writeonce"
)

const repo = "docker.io/library/ubuntu"

func TestHandlerTagPut(t *testing.T) {
	body := `{"schemaVersion":2}`
	pushed := digest.FromString(body)
	other := digest.FromString("other")

	for _, c := range []struct {
		name       string
		tags       map[string]digest.Digest
		wantStatus int
		wantCalls  int
	}{
		{"new tag", nil, http.StatusCreated, 1},
		{"same digest", map[string]digest.Digest{repo + ":v1": pushed}, http.StatusCreated, 1},
		{"different digest", map[string]digest.Digest{repo + ":v1": other}, http.StatusConflict, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			next := &fakeNext{status: http.StatusCreated}
			h := writeonce.NewHandler(next, &fakeTags{tags: c.tags})

			rec := serve(t, h, http.MethodPut, "/v2/"+repo+"/manifests/v1", body)

			if rec.Code != c.wantStatus || next.calls != c.wantCalls {
				t.Fatalf("status %d, next calls %d, want %d and %d, body %s",
					rec.Code, next.calls, c.wantStatus, c.wantCalls, rec.Body)
			}

			if c.wantCalls == 1 && next.body != body {
				t.Errorf("next got body %q, want %q", next.body, body)
			}
		})
	}
}

func TestHandlerConflictBody(t *testing.T) {
	body := `{"schemaVersion":2}`
	old := digest.FromString("old")

	h := writeonce.NewHandler(
		&fakeNext{status: http.StatusCreated},
		&fakeTags{tags: map[string]digest.Digest{"a/b.c/d:24.04": old}},
	)

	rec := serve(t, h, http.MethodPut, "/v2/a/b.c/d/manifests/24.04", body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409", rec.Code)
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q, want application/json", got)
	}

	want := `{"errors":[{"code":"DENIED","message":"write-once: tag 24.04 points at ` +
		old.String() + `, refusing ` + digest.FromString(body).String() + `"}]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("body\n%s\nwant\n%s", got, want)
	}
}

func TestHandlerPassesThrough(t *testing.T) {
	old := digest.FromString("old")
	tags := map[string]digest.Digest{repo + ":v1": old}

	for _, c := range []struct {
		method, path string
	}{
		{http.MethodPut, "/v2/" + repo + "/manifests/" + digest.FromString("x").String()},
		{http.MethodPut, "/v2/" + repo + "/manifests/sha256:malformed"},
		{http.MethodPut, "/v2/" + repo + "/manifests/.."},
		{http.MethodPut, "/v2/" + repo + "/blobs/uploads/id"},
		{http.MethodPut, "/v2/UPPER/manifests/v1"},
		{http.MethodGet, "/v2/" + repo + "/manifests/v1"},
		{http.MethodHead, "/v2/" + repo + "/manifests/v1"},
		{http.MethodDelete, "/v2/" + repo + "/manifests/v1"},
		{http.MethodGet, "/v2/"},
	} {
		next := &fakeNext{status: http.StatusTeapot}
		resolver := &fakeTags{tags: tags}
		h := writeonce.NewHandler(next, resolver)

		rec := serve(t, h, c.method, c.path, `{"schemaVersion":2}`)
		if rec.Code != http.StatusTeapot || next.calls != 1 {
			t.Errorf("%s %s: status %d, next calls %d", c.method, c.path, rec.Code, next.calls)
		}

		if resolver.calls != 0 {
			t.Errorf("%s %s: resolver called %d times", c.method, c.path, resolver.calls)
		}
	}
}

func TestHandlerOversizedBody(t *testing.T) {
	body := `{"schemaVersion":2}` + strings.Repeat(" ", 4<<20)
	next := &fakeNext{status: http.StatusBadRequest}
	resolver := &fakeTags{tags: map[string]digest.Digest{repo + ":v1": digest.FromString("old")}}
	h := writeonce.NewHandler(next, resolver)

	rec := serve(t, h, http.MethodPut, "/v2/"+repo+"/manifests/v1", body)

	if rec.Code != http.StatusBadRequest || next.body != body {
		t.Errorf("status %d, next got %d bytes, want 400 and %d bytes",
			rec.Code, len(next.body), len(body))
	}

	if resolver.calls != 0 {
		t.Errorf("resolver called %d times above the size bound", resolver.calls)
	}
}

func TestHandlerResolverError(t *testing.T) {
	next := &fakeNext{status: http.StatusCreated}
	h := writeonce.NewHandler(next, &fakeTags{err: errors.New("broken store")})

	rec := serve(t, h, http.MethodPut, "/v2/"+repo+"/manifests/v1", `{"schemaVersion":2}`)

	if rec.Code != http.StatusInternalServerError || next.calls != 0 {
		t.Errorf("status %d, next calls %d, want 500 and 0", rec.Code, next.calls)
	}

	if !strings.Contains(rec.Body.String(), `"code":"UNKNOWN"`) {
		t.Errorf("body %s, want code UNKNOWN", rec.Body)
	}
}

func serve(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// fakeNext stands in for the registry. It reads the whole request body and
// answers with status.
type fakeNext struct {
	status int

	calls int
	body  string
}

func (n *fakeNext) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.calls++

	b, _ := io.ReadAll(r.Body)
	n.body = string(b)

	w.WriteHeader(n.status)
}

// fakeTags resolves tags keyed by <repo>:<tag>.
type fakeTags struct {
	tags map[string]digest.Digest
	err  error

	calls int
}

func (f *fakeTags) ResolveTag(_ context.Context, repo, tag string) (digest.Digest, bool, error) {
	f.calls++

	if f.err != nil {
		return "", false, f.err
	}

	dgst, ok := f.tags[repo+":"+tag]

	return dgst, ok, nil
}
