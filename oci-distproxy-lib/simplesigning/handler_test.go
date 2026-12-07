package simplesigning_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

const (
	testRepo = "docker.io/library/busybox"
	skipped  = "simplesigning: referrer skipped"
	leftOut  = "simplesigning: signature artifact left out"
)

func TestHandlerStoreErrors(t *testing.T) {
	subject := digest.FromString("subject")
	referrer := digest.FromString("referrer")

	for _, tc := range []struct {
		name      string
		referrers fakeReferrers
		manifests fakeManifests
		want      int
		wantBody  string
		wantLog   string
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
			name:      "referrer too large",
			referrers: fakeReferrers{dgsts: []digest.Digest{referrer}},
			manifests: fakeManifests{err: fmt.Errorf("read: %w", simplesigning.ErrManifestTooLarge)},
			want:      http.StatusOK,
			wantBody:  `{"signatures":[]}`,
			wantLog:   skipped,
		},
		{
			name:      "referrer no JSON",
			referrers: fakeReferrers{dgsts: []digest.Digest{referrer}},
			manifests: fakeManifests{bodies: map[digest.Digest][]byte{referrer: []byte("not json")}},
			want:      http.StatusOK,
			wantBody:  `{"signatures":[]}`,
			wantLog:   skipped,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &logBuffer{}
			h := simplesigning.NewHandler(
				http.NotFoundHandler(), tc.referrers, &tc.manifests, fakeBlobs{}, logs.logger(),
			)

			rec := getSignatures(t, h, subject)

			if rec.Code != tc.want || (tc.wantBody != "" && rec.Body.String() != tc.wantBody) {
				t.Errorf("status %d, body %s; want %d %s", rec.Code, rec.Body, tc.want, tc.wantBody)
			}

			if got := logs.count(skipped) + logs.count(leftOut); tc.wantLog == "" && got != 0 {
				t.Errorf("%d warnings, want none; logs:\n%s", got, logs)
			}

			if tc.wantLog != "" && logs.count(tc.wantLog) != 1 {
				t.Errorf("logs:\n%s\nwant one %q", logs, tc.wantLog)
			}
		})
	}
}

func TestHandlerSkipsBrokenArtifacts(t *testing.T) {
	subject := digest.FromString("subject")
	good := newSignature(subject, "good signature")

	// The registry stores no digest this short, so only a fake store yields
	// one.
	short := digest.Digest("sha256:" + strings.Repeat("a", 16))
	mismatch := newSignature(subject, "declared content")
	wrongSize := newSignature(subject, "declared size")

	manifests := fakeManifests{bodies: map[digest.Digest][]byte{
		good.dgst:              good.body,
		short:                  good.body,
		mismatch.dgst:          mismatch.body,
		wrongSize.dgst:         wrongSize.body,
		digest.FromString("x"): []byte("not json"),
	}}
	blobs := fakeBlobs{
		good.layer:      []byte("good signature"),
		mismatch.layer:  []byte("other content!!!"),
		wrongSize.layer: []byte("declared size and more"),
	}

	logs := &logBuffer{}
	h := simplesigning.NewHandler(
		http.NotFoundHandler(),
		fakeReferrers{dgsts: []digest.Digest{
			short, mismatch.dgst, digest.FromString("x"), wrongSize.dgst, good.dgst,
		}},
		&manifests, blobs, logs.logger(),
	)

	rec := getSignatures(t, h, subject)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s; want 200", rec.Code, rec.Body)
	}

	var list signatureList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}

	if len(list.Signatures) != 1 || string(list.Signatures[0].Content) != "good signature" {
		t.Errorf("signatures %+v, want the good one only", list.Signatures)
	}

	for _, want := range []string{"too short to name a signature", "do not match the descriptor"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs:\n%s\nwant %q", logs, want)
		}
	}

	if logs.count(leftOut) != 3 || logs.count(skipped) != 1 {
		t.Errorf("logs:\n%s\nwant 3 %q and 1 %q", logs, leftOut, skipped)
	}
}

func TestHandlerStopsAboveMaxSignatures(t *testing.T) {
	subject := digest.FromString("subject")

	manifests := fakeManifests{bodies: map[digest.Digest][]byte{}}

	var dgsts []digest.Digest

	// Broken artifacts come first and do not count toward the bound.
	for i := range 10 {
		broken := newSignature(digest.FromString("other subject"), fmt.Sprint("broken ", i))
		manifests.bodies[broken.dgst] = broken.body
		dgsts = append(dgsts, broken.dgst)
	}

	for i := range simplesigning.MaxSignatures + 10 {
		sig := newSignature(subject, fmt.Sprint("signature ", i))
		manifests.bodies[sig.dgst] = sig.body
		dgsts = append(dgsts, sig.dgst)
	}

	t.Run("at the bound", func(t *testing.T) {
		m := fakeManifests{bodies: manifests.bodies}
		h := simplesigning.NewHandler(
			http.NotFoundHandler(),
			fakeReferrers{dgsts: dgsts[:10+simplesigning.MaxSignatures]},
			&m, fakeBlobs{}, nil,
		)

		if rec := getSignatures(t, h, subject); rec.Code != http.StatusOK {
			t.Errorf("status %d, body %s; want 200", rec.Code, rec.Body)
		}
	})

	t.Run("above the bound", func(t *testing.T) {
		m := fakeManifests{bodies: manifests.bodies}
		h := simplesigning.NewHandler(
			http.NotFoundHandler(), fakeReferrers{dgsts: dgsts}, &m, fakeBlobs{}, nil,
		)

		if rec := getSignatures(t, h, subject); rec.Code != http.StatusInternalServerError {
			t.Errorf("status %d, body %s; want 500", rec.Code, rec.Body)
		}

		if want := 10 + simplesigning.MaxSignatures + 1; m.reads != want {
			t.Errorf("%d referrer reads, want %d", m.reads, want)
		}
	})
}

func TestHandlerPassesOtherPaths(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	h := simplesigning.NewHandler(next, fakeReferrers{}, &fakeManifests{}, fakeBlobs{}, nil)

	for _, path := range []string{
		"/v2/docker.io/library/busybox/manifests/1.37.0",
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

func getSignatures(t *testing.T, h http.Handler, subject digest.Digest) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/extensions/v2/"+testRepo+"/signatures/"+subject.String(), nil))

	return rec
}

// testSignature is a signature artifact of a fake store.
type testSignature struct {
	dgst  digest.Digest
	body  []byte
	layer digest.Digest
}

// newSignature returns a well-formed signature artifact of subject whose
// layer declares content.
func newSignature(subject digest.Digest, content string) testSignature {
	m := ocispec.Manifest{
		SchemaVersion: 2,
		MediaType:     ocispec.MediaTypeImageManifest,
		ArtifactType:  simplesigning.ArtifactType,
		Config:        ocispec.DescriptorEmptyJSON,
		Layers: []ocispec.Descriptor{{
			MediaType: simplesigning.LayerMediaType,
			Digest:    digest.FromString(content),
			Size:      int64(len(content)),
		}},
		Subject: &ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: subject},
	}

	body, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}

	return testSignature{dgst: digest.FromBytes(body), body: body, layer: m.Layers[0].Digest}
}

type signatureList struct {
	Signatures []signatureEntry `json:"signatures"`
}

type signatureEntry struct {
	Name    string `json:"name"`
	Content []byte `json:"content"`
}

type fakeReferrers struct {
	dgsts []digest.Digest
	err   error
}

func (f fakeReferrers) Referrers(context.Context, string, digest.Digest) ([]digest.Digest, error) {
	return f.dgsts, f.err
}

// fakeManifests serves bodies, or err for every read when err is set. It
// counts the reads.
type fakeManifests struct {
	bodies map[digest.Digest][]byte
	err    error
	reads  int
}

func (f *fakeManifests) ReadManifestLimited(
	_ context.Context,
	_ string,
	dgst digest.Digest,
	_ int64,
) ([]byte, error) {
	f.reads++

	if f.err != nil {
		return nil, f.err
	}

	body, ok := f.bodies[dgst]
	if !ok {
		return nil, fs.ErrNotExist
	}

	return body, nil
}

type fakeBlobs map[digest.Digest][]byte

func (f fakeBlobs) ReadBlob(
	_ context.Context,
	_ string,
	dgst digest.Digest,
	_ int64,
) ([]byte, error) {
	content, ok := f[dgst]
	if !ok {
		return nil, fs.ErrNotExist
	}

	return content, nil
}

// logBuffer collects the text log entries of a handler.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, nil))
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

// count returns the number of entries with message msg.
func (l *logBuffer) count(msg string) int {
	return strings.Count(l.String(), fmt.Sprintf("msg=%q", msg))
}
