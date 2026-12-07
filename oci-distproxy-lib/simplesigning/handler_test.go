package simplesigning_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

func TestHandlerStoreErrors(t *testing.T) {
	subject := digest.FromString("subject")
	referrer := digest.FromString("referrer")
	path := "/extensions/v2/docker.io/library/busybox/signatures/" + subject.String()

	for _, tc := range []struct {
		name      string
		referrers fakeReferrers
		manifests fakeManifests
		want      int
		wantBody  string
	}{
		{
			name:      "listing fails",
			referrers: fakeReferrers{err: errors.New("disk on fire")},
			want:      http.StatusInternalServerError,
		},
		{
			name:      "unknown repository as not found",
			referrers: fakeReferrers{err: fmt.Errorf("list: %w", fs.ErrNotExist)},
			want:      http.StatusOK,
			wantBody:  `{"signatures":[]}`,
		},
		{
			name:      "referrer read fails",
			referrers: fakeReferrers{dgsts: []digest.Digest{referrer}},
			manifests: fakeManifests{err: errors.New("disk on fire")},
			want:      http.StatusInternalServerError,
		},
		{
			name:      "referrer gone",
			referrers: fakeReferrers{dgsts: []digest.Digest{referrer}},
			manifests: fakeManifests{err: fmt.Errorf("read: %w", fs.ErrNotExist)},
			want:      http.StatusOK,
			wantBody:  `{"signatures":[]}`,
		},
		{
			name:      "referrer no JSON",
			referrers: fakeReferrers{dgsts: []digest.Digest{referrer}},
			manifests: fakeManifests{body: []byte("not json")},
			want:      http.StatusOK,
			wantBody:  `{"signatures":[]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := simplesigning.NewHandler(
				http.NotFoundHandler(), tc.referrers, tc.manifests, fakeBlobs{}, nil,
			)

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))

			if rec.Code != tc.want || (tc.wantBody != "" && rec.Body.String() != tc.wantBody) {
				t.Errorf("status %d, body %s; want %d %s", rec.Code, rec.Body, tc.want, tc.wantBody)
			}
		})
	}
}

func TestHandlerPassesOtherPaths(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	h := simplesigning.NewHandler(next, fakeReferrers{}, fakeManifests{}, fakeBlobs{}, nil)

	for _, path := range []string{
		"/v2/docker.io/library/busybox/manifests/latest",
		"/extensions/v2/",
		"/extensions/v2/signatures/sha256:abc",
		"/extensions/v2/docker.io/library/busybox/other/sha256:abc",
		"/extensions/v3/docker.io/library/busybox/signatures/sha256:abc",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))

		if rec.Code != http.StatusTeapot {
			t.Errorf("GET %s: status %d, want the status of next", path, rec.Code)
		}

		if got := rec.Header().Get(simplesigning.HeaderSupportsSignatures); got != "" {
			t.Errorf("GET %s: header %q, want none", path, got)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v2/", nil))

	if got := rec.Header().Get(simplesigning.HeaderSupportsSignatures); got != "" {
		t.Errorf("POST /v2/: header %q, want none", got)
	}
}

type fakeReferrers struct {
	dgsts []digest.Digest
	err   error
}

func (f fakeReferrers) Referrers(context.Context, string, digest.Digest) ([]digest.Digest, error) {
	return f.dgsts, f.err
}

type fakeManifests struct {
	body []byte
	err  error
}

func (f fakeManifests) ReadManifest(
	context.Context,
	string,
	digest.Digest,
) (string, []byte, error) {
	return "", f.body, f.err
}

type fakeBlobs struct{}

func (fakeBlobs) ReadBlob(context.Context, string, digest.Digest, int64) ([]byte, error) {
	return nil, fs.ErrNotExist
}
