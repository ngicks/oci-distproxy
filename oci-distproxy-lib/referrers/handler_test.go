package referrers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/referrers"
)

const (
	repo          = "docker.io/library/ubuntu"
	mediaTypeIdx  = "application/vnd.oci.image.index.v1+json"
	mediaTypeMani = "application/vnd.oci.image.manifest.v1+json"
)

var subject = digest.FromString("subject")

func TestPutWithSubject(t *testing.T) {
	body := artifact(t, "sbom", "application/vnd.example.sbom", subject)
	dgst := digest.FromString(body)

	for _, c := range []struct {
		status      int
		wantIndexed bool
	}{
		{http.StatusCreated, true},
		{http.StatusBadRequest, false},
		{http.StatusMethodNotAllowed, false},
	} {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			store := newFakeStore()
			next := &fakeNext{status: c.status, contentDigest: dgst.String()}
			h := referrers.NewHandler(next, store, store)

			rec := serve(t, h, http.MethodPut, "/v2/"+repo+"/manifests/v1", body)

			if rec.Code != c.status {
				t.Errorf("status %d, want %d", rec.Code, c.status)
			}

			if next.body != body {
				t.Errorf("next got body %q, want %q", next.body, body)
			}

			wantHeader := ""
			if c.wantIndexed {
				wantHeader = subject.String()
			}

			if got := rec.Header().Get("OCI-Subject"); got != wantHeader {
				t.Errorf("OCI-Subject %q, want %q", got, wantHeader)
			}

			var want []digest.Digest
			if c.wantIndexed {
				want = []digest.Digest{dgst}
			}

			assertEntries(t, store, repo, subject, want...)
		})
	}
}

func TestPutWithoutSubject(t *testing.T) {
	store := newFakeStore()
	next := &fakeNext{status: http.StatusCreated}
	h := referrers.NewHandler(next, store, store)

	body := `{"schemaVersion":2,"config":{"mediaType":"a"},"layers":[]}`
	rec := serve(t, h, http.MethodPut, "/v2/"+repo+"/manifests/v1", body)

	if next.body != body {
		t.Errorf("next got body %q, want %q", next.body, body)
	}

	if got := rec.Header().Get("OCI-Subject"); got != "" {
		t.Errorf("OCI-Subject %q, want none", got)
	}

	if len(store.entries) != 0 {
		t.Errorf("index entries %v, want none", store.entries)
	}
}

func TestPutOversizedBody(t *testing.T) {
	store := newFakeStore()
	next := &fakeNext{status: http.StatusCreated}
	h := referrers.NewHandler(next, store, store)

	padding := strings.Repeat(" ", 4<<20)
	body := artifact(t, "big", "a", subject) + padding
	serve(t, h, http.MethodPut, "/v2/"+repo+"/manifests/v1", body)

	if next.body != body {
		t.Errorf("next got %d bytes, want %d", len(next.body), len(body))
	}

	if len(store.entries) != 0 {
		t.Errorf("index entries %v, want none above the size bound", store.entries)
	}
}

func TestGetReferrers(t *testing.T) {
	store := newFakeStore()
	h := referrers.NewHandler(&fakeNext{status: http.StatusTeapot}, store, store)

	sbom := store.addManifest(repo, mediaTypeMani, artifact(t, "sbom", "application/sbom", subject))
	sig := store.addManifest(repo, mediaTypeMani, artifact(t, "sig", "", subject))
	idx := store.addManifest(repo, mediaTypeIdx, fmt.Sprintf(
		`{"schemaVersion":2,"manifests":[],"subject":{"digest":%q},"annotations":{"k":"idx"}}`,
		subject,
	))
	gone := digest.FromString("deleted manifest")

	for _, d := range []digest.Digest{sbom, sig, idx, gone} {
		if err := store.AddReferrer(t.Context(), repo, subject, d); err != nil {
			t.Fatal(err)
		}
	}

	rec := serve(t, h, http.MethodGet, "/v2/"+repo+"/referrers/"+subject.String(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}

	if got := rec.Header().Get("OCI-Filters-Applied"); got != "" {
		t.Errorf("OCI-Filters-Applied %q without a filter", got)
	}

	got := decodeIndex(t, rec)
	want := []descriptor{
		{
			mediaTypeMani,
			sbom,
			store.size(repo, sbom),
			"application/sbom",
			map[string]string{"k": "sbom"},
		},
		{mediaTypeMani, sig, store.size(repo, sig), "application/vnd.oci.empty.v1+json",
			map[string]string{"k": "sig"}},
		{mediaTypeIdx, idx, store.size(repo, idx), "", map[string]string{"k": "idx"}},
	}
	slices.SortFunc(want, func(a, b descriptor) int {
		return strings.Compare(a.Digest.String(), b.Digest.String())
	})

	assertDescriptors(t, got, want)

	rec = serve(
		t,
		h,
		http.MethodGet,
		"/v2/"+repo+"/referrers/"+subject.String()+"?artifactType=application/sbom",
		"",
	)

	if got := rec.Header().Get("OCI-Filters-Applied"); got != "artifactType" {
		t.Errorf("OCI-Filters-Applied %q, want artifactType", got)
	}

	sbomOnly := slices.DeleteFunc(want, func(d descriptor) bool { return d.Digest != sbom })
	assertDescriptors(t, decodeIndex(t, rec), sbomOnly)
}

func TestGetReferrersEmpty(t *testing.T) {
	store := newFakeStore()
	h := referrers.NewHandler(&fakeNext{status: http.StatusTeapot}, store, store)

	rec := serve(t, h, http.MethodGet, "/v2/never/pushed/referrers/"+subject.String(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}

	if got := rec.Header().Get("Content-Type"); got != mediaTypeIdx {
		t.Errorf("Content-Type %q, want %q", got, mediaTypeIdx)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if string(raw["manifests"]) != "[]" {
		t.Errorf("manifests %s, want []", raw["manifests"])
	}
}

func TestGetReferrersRejects(t *testing.T) {
	store := newFakeStore()
	next := &fakeNext{status: http.StatusTeapot}
	h := referrers.NewHandler(next, store, store)

	for _, c := range []struct {
		method, path string
		wantStatus   int
		wantCode     string
	}{
		{
			http.MethodGet,
			"/v2/" + repo + "/referrers/sha256:abc",
			http.StatusBadRequest,
			"DIGEST_INVALID",
		},
		{http.MethodGet, "/v2/" + repo + "/referrers/latest", http.StatusBadRequest, "DIGEST_INVALID"},
		{
			http.MethodGet,
			"/v2/" + strings.Repeat("a/", 200) + "a/referrers/" + subject.String(),
			http.StatusBadRequest,
			"NAME_INVALID",
		},
		{
			http.MethodPost,
			"/v2/" + repo + "/referrers/" + subject.String(),
			http.StatusMethodNotAllowed,
			"UNSUPPORTED",
		},
		{
			http.MethodHead,
			"/v2/" + repo + "/referrers/" + subject.String(),
			http.StatusMethodNotAllowed,
			"UNSUPPORTED",
		},
	} {
		rec := serve(t, h, c.method, c.path, "")

		if rec.Code != c.wantStatus {
			t.Errorf("%s %s: status %d, want %d", c.method, c.path, rec.Code, c.wantStatus)
			continue
		}

		if next.calls != 0 {
			t.Errorf("%s %s: request reached next", c.method, c.path)
		}

		if c.method == http.MethodHead {
			continue
		}

		var body errorsBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Errors) != 1 {
			t.Errorf("%s %s: error body %s: %v", c.method, c.path, rec.Body, err)
			continue
		}

		if body.Errors[0].Code != c.wantCode {
			t.Errorf("%s %s: code %q, want %q", c.method, c.path, body.Errors[0].Code, c.wantCode)
		}
	}
}

func TestRoutesPassThrough(t *testing.T) {
	for _, c := range []struct {
		method, path string
	}{
		// A repository named a/referrers/b.
		{http.MethodGet, "/v2/a/referrers/b/manifests/x"},
		{http.MethodGet, "/v2/a/referrers/b/blobs/" + subject.String()},
		{http.MethodGet, "/v2/a/referrers/b/tags/list"},
		{http.MethodGet, "/v2/"},
		{http.MethodGet, "/v2/_catalog"},
		{http.MethodGet, "/v2/" + repo + "/manifests/" + subject.String()},
		{http.MethodGet, "/v2/UPPER/referrers/" + subject.String()},
		{http.MethodPost, "/v2/" + repo + "/blobs/uploads/"},
	} {
		next := &fakeNext{status: http.StatusTeapot}
		h := referrers.NewHandler(next, newFakeStore(), newFakeStore())

		rec := serve(t, h, c.method, c.path, "")
		if rec.Code != http.StatusTeapot || next.calls != 1 || next.path != c.path {
			t.Errorf("%s %s: status %d, next saw %q", c.method, c.path, rec.Code, next.path)
		}
	}
}

func TestPutManifestInRepositoryNamedReferrers(t *testing.T) {
	const nested = "a/referrers/b"

	store := newFakeStore()
	body := artifact(t, "nested", "a", subject)
	next := &fakeNext{status: http.StatusCreated, contentDigest: digest.FromString(body).String()}
	h := referrers.NewHandler(next, store, store)

	rec := serve(t, h, http.MethodPut, "/v2/"+nested+"/manifests/x", body)
	if got := rec.Header().Get("OCI-Subject"); got != subject.String() {
		t.Errorf("OCI-Subject %q, want %q", got, subject)
	}

	assertEntries(t, store, nested, subject, digest.FromString(body))
}

func TestDeleteManifest(t *testing.T) {
	for _, c := range []struct {
		name        string
		status      int
		byTag       bool
		wantRemoved bool
	}{
		{"accepted", http.StatusAccepted, false, true},
		{"not found", http.StatusNotFound, false, false},
		{"read only", http.StatusMethodNotAllowed, false, false},
		{"by tag", http.StatusAccepted, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := newFakeStore()
			dgst := store.addManifest(repo, mediaTypeMani, artifact(t, "sig", "a", subject))

			if err := store.AddReferrer(t.Context(), repo, subject, dgst); err != nil {
				t.Fatal(err)
			}

			next := &fakeNext{status: c.status}
			h := referrers.NewHandler(next, store, store)

			ref := dgst.String()
			if c.byTag {
				ref = "v1"
			}

			rec := serve(t, h, http.MethodDelete, "/v2/"+repo+"/manifests/"+ref, "")
			if rec.Code != c.status || next.calls != 1 {
				t.Fatalf("status %d, next calls %d", rec.Code, next.calls)
			}

			if c.wantRemoved {
				assertEntries(t, store, repo, subject)
			} else {
				assertEntries(t, store, repo, subject, dgst)
			}
		})
	}
}

func TestDeleteUnknownManifestPassesThrough(t *testing.T) {
	store := newFakeStore()
	next := &fakeNext{status: http.StatusNotFound}
	h := referrers.NewHandler(next, store, store)

	rec := serve(t, h, http.MethodDelete, "/v2/"+repo+"/manifests/"+subject.String(), "")
	if rec.Code != http.StatusNotFound || next.calls != 1 {
		t.Errorf("status %d, next calls %d", rec.Code, next.calls)
	}
}

func TestStoreFailures(t *testing.T) {
	body := artifact(t, "sig", "a", subject)
	dgst := digest.FromString(body)

	for _, c := range []struct {
		method, path, body string
		nextStatus         int
		wantStatus         int
		wantNextCalls      int
	}{
		// The manifest is stored, so the status stays 201 without OCI-Subject.
		{http.MethodPut, "/v2/" + repo + "/manifests/v1", body, http.StatusCreated,
			http.StatusCreated, 1},
		// The subject of the manifest is unknown, so the delete does not run.
		{http.MethodDelete, "/v2/" + repo + "/manifests/" + dgst.String(), "",
			http.StatusAccepted, http.StatusInternalServerError, 0},
		{http.MethodGet, "/v2/" + repo + "/referrers/" + subject.String(), "",
			http.StatusTeapot, http.StatusInternalServerError, 0},
	} {
		store := newFakeStore()
		store.err = errors.New("broken store")
		next := &fakeNext{status: c.nextStatus, contentDigest: dgst.String()}
		h := referrers.NewHandler(next, store, store)

		rec := serve(t, h, c.method, c.path, c.body)

		if rec.Code != c.wantStatus || next.calls != c.wantNextCalls {
			t.Errorf(
				"%s %s: status %d, next calls %d, want %d and %d",
				c.method, c.path, rec.Code, next.calls, c.wantStatus, c.wantNextCalls,
			)
		}

		if got := rec.Header().Get("OCI-Subject"); got != "" {
			t.Errorf("%s %s: OCI-Subject %q, want none", c.method, c.path, got)
		}
	}
}

func serve(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func artifact(t *testing.T, seed, artifactType string, subject digest.Digest) string {
	b, err := json.Marshal(artifactJson{
		SchemaVersion: 2,
		MediaType:     mediaTypeMani,
		ArtifactType:  artifactType,
		Config: descriptorRefJson{
			MediaType: "application/vnd.oci.empty.v1+json",
			Digest:    digest.FromString("{}").String(),
			Size:      2,
		},
		Layers:      []descriptorRefJson{},
		Subject:     descriptorRefJson{MediaType: mediaTypeMani, Digest: subject.String(), Size: 1},
		Annotations: map[string]string{"k": seed},
	})
	if err != nil {
		t.Fatalf("marshal artifact: %v", err)
	}

	return string(b)
}

type artifactJson struct {
	SchemaVersion int                 `json:"schemaVersion"`
	MediaType     string              `json:"mediaType"`
	ArtifactType  string              `json:"artifactType,omitzero"`
	Config        descriptorRefJson   `json:"config"`
	Layers        []descriptorRefJson `json:"layers"`
	Subject       descriptorRefJson   `json:"subject"`
	Annotations   map[string]string   `json:"annotations"`
}

type descriptorRefJson struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int    `json:"size"`
}

type descriptor struct {
	MediaType    string            `json:"mediaType"`
	Digest       digest.Digest     `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType"`
	Annotations  map[string]string `json:"annotations"`
}

type indexJson struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Manifests     []descriptor `json:"manifests"`
}

type errorsBody struct {
	Errors []errorJson `json:"errors"`
}

type errorJson struct {
	Code string `json:"code"`
}

func decodeIndex(t *testing.T, rec *httptest.ResponseRecorder) []descriptor {
	t.Helper()

	if got := rec.Header().Get("Content-Type"); got != mediaTypeIdx {
		t.Errorf("Content-Type %q, want %q", got, mediaTypeIdx)
	}

	var idx indexJson
	if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
		t.Fatalf("decode index %s: %v", rec.Body, err)
	}

	if idx.SchemaVersion != 2 || idx.MediaType != mediaTypeIdx {
		t.Errorf("index header %d %q", idx.SchemaVersion, idx.MediaType)
	}

	return idx.Manifests
}

func assertDescriptors(t *testing.T, got, want []descriptor) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("descriptors %+v, want %+v", got, want)
	}

	for i := range got {
		g, w := got[i], want[i]
		if g.MediaType != w.MediaType || g.Digest != w.Digest || g.Size != w.Size ||
			g.ArtifactType != w.ArtifactType || !mapsEqual(g.Annotations, w.Annotations) {
			t.Errorf("descriptor %d: %+v, want %+v", i, g, w)
		}
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		if b[k] != v {
			return false
		}
	}

	return true
}

func assertEntries(
	t *testing.T,
	store *fakeStore,
	repo string,
	subject digest.Digest,
	want ...digest.Digest,
) {
	t.Helper()

	got, err := store.Referrers(t.Context(), repo, subject)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got, want) {
		t.Errorf("index entries %v, want %v", got, want)
	}
}

// fakeNext stands in for the registry. It reads the whole request body and
// answers with status.
type fakeNext struct {
	status        int
	contentDigest string

	calls int
	path  string
	body  string
}

func (n *fakeNext) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.calls++
	n.path = r.URL.Path

	b, _ := io.ReadAll(r.Body)
	n.body = string(b)

	if n.contentDigest != "" {
		w.Header().Set("Docker-Content-Digest", n.contentDigest)
	}

	w.WriteHeader(n.status)
}

type entryKey struct {
	repo     string
	subject  digest.Digest
	referrer digest.Digest
}

type storedManifest struct {
	mediaType string
	body      []byte
}

type fakeStore struct {
	// err, when set, fails every method.
	err error

	mu        sync.Mutex
	entries   map[entryKey]struct{}
	manifests map[string]storedManifest
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		entries:   map[entryKey]struct{}{},
		manifests: map[string]storedManifest{},
	}
}

func (s *fakeStore) addManifest(repo, mediaType, body string) digest.Digest {
	s.mu.Lock()
	defer s.mu.Unlock()

	dgst := digest.FromString(body)
	s.manifests[repo+"@"+dgst.String()] = storedManifest{mediaType, []byte(body)}

	return dgst
}

func (s *fakeStore) size(repo string, dgst digest.Digest) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return int64(len(s.manifests[repo+"@"+dgst.String()].body))
}

func (s *fakeStore) AddReferrer(
	_ context.Context,
	repo string,
	subject, referrer digest.Digest,
) error {
	if s.err != nil {
		return s.err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries[entryKey{repo, subject, referrer}] = struct{}{}

	return nil
}

func (s *fakeStore) RemoveReferrer(
	_ context.Context,
	repo string,
	subject, referrer digest.Digest,
) error {
	if s.err != nil {
		return s.err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.entries, entryKey{repo, subject, referrer})

	return nil
}

func (s *fakeStore) Referrers(
	_ context.Context,
	repo string,
	subject digest.Digest,
) ([]digest.Digest, error) {
	if s.err != nil {
		return nil, s.err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var out []digest.Digest

	for k := range s.entries {
		if k.repo == repo && k.subject == subject {
			out = append(out, k.referrer)
		}
	}

	slices.Sort(out)

	return out, nil
}

func (s *fakeStore) ReadManifest(
	_ context.Context,
	repo string,
	dgst digest.Digest,
) (string, []byte, error) {
	if s.err != nil {
		return "", nil, s.err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok := s.manifests[repo+"@"+dgst.String()]
	if !ok {
		return "", nil, fmt.Errorf("manifest %s@%s: %w", repo, dgst, fs.ErrNotExist)
	}

	return m.mediaType, bytes.Clone(m.body), nil
}
