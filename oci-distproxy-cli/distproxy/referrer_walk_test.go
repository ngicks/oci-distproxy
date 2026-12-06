package distproxy

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestStoreReferrers(t *testing.T) {
	fx := newMultiPlatform()
	platform, index := fx.platform, fx.index

	sig := referrerOf(testManifest(), mediaTypeImageManifest, "signature")
	sbom := referrerOf(testManifest(), mediaTypeImageManifest, "sbom")
	sigOfSbom := referrerOf(sbom, mediaTypeImageManifest, "signature of sbom")
	ofPlatform := referrerOf(platform, mediaTypeImageManifest, "signature of platform")
	ofIndex := referrerOf(index, ocispec.MediaTypeImageIndex, "signature of index")

	for _, tc := range []struct {
		name      string
		referrers [][]byte
		ref       string
		want      [][]byte
	}{
		{name: "none", ref: "v1"},
		{name: "one", referrers: [][]byte{sig}, ref: "v1", want: [][]byte{sig}},
		{
			name:      "by digest",
			referrers: [][]byte{sig},
			ref:       digest(testManifest()),
			want:      [][]byte{sig},
		},
		{
			name:      "nested",
			referrers: [][]byte{sbom, sigOfSbom},
			ref:       "v1",
			want:      [][]byte{sbom, sigOfSbom},
		},
		{
			name:      "index",
			referrers: [][]byte{ofPlatform, ofIndex, sig},
			ref:       "multi",
			want:      [][]byte{sig, ofPlatform, ofIndex},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store.Dir = filepath.Join(t.TempDir(), "store")

			sess := startTestSession(t, cfg, SessionOption{})
			baseUrl := "http://" + sess.Addr()

			resp, body := pushImage(t, baseUrl, testRepo, "v1")
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
			}

			fx.seed(t, baseUrl, testRepo, "multi")

			for _, r := range tc.referrers {
				putManifest(t, baseUrl, digest(r), mediaTypeImageManifest, r)
			}

			got, err := storeReferrers(t.Context(), sess.Handler(), testRepo, tc.ref)
			if err != nil {
				t.Fatal(err)
			}

			assertDigests(t, got, tc.want)
		})
	}
}

func TestStoreReferrersMissingRef(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Store.Dir = filepath.Join(t.TempDir(), "store")

	sess := startTestSession(t, cfg, SessionOption{})

	_, err := storeReferrers(t.Context(), sess.Handler(), testRepo, "absent")
	if err == nil || !strings.Contains(err.Error(), "absent") ||
		!strings.Contains(err.Error(), testRepo) {
		t.Errorf("err = %v, want one naming the ref and the repository", err)
	}
}

// TestStoreReferrersPages reads referrers that a stub serves on two pages,
// because the server of a session answers on one page.
func TestStoreReferrersPages(t *testing.T) {
	root := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`)
	a := referrerOf(root, mediaTypeImageManifest, "a")
	b := referrerOf(root, mediaTypeImageManifest, "b")

	stub := stubRegistry{}
	stub.manifest("v1", root)
	stub.manifest(digest(a), a)
	stub.manifest(digest(b), b)
	stub.referrers(digest(a))
	stub.referrers(digest(b))
	stub.referrersPage(
		"/v2/repo/referrers/"+digest(root),
		`<http://registry.example/v2/repo/referrers/`+digest(root)+`?last=a>; rel="next"`,
		a,
	)
	stub.referrersPage("/v2/repo/referrers/"+digest(root)+"?last=a", "", b)

	got, err := storeReferrers(t.Context(), stub, "repo", "v1")
	if err != nil {
		t.Fatal(err)
	}

	assertDigests(t, got, [][]byte{a, b})
}

// TestStoreReferrersCycle lets a stub list each of two manifests as a
// referrer of the other, which no registry of content-addressed manifests
// can, and checks that the walk ends.
func TestStoreReferrersCycle(t *testing.T) {
	root := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`)
	other := referrerOf(root, mediaTypeImageManifest, "other")

	stub := stubRegistry{}
	stub.manifest("v1", root)
	stub.manifest(digest(other), other)
	stub.referrers(digest(root), other, other)
	stub.referrers(digest(other), root, other)

	got, err := storeReferrers(t.Context(), stub, "repo", "v1")
	if err != nil {
		t.Fatal(err)
	}

	assertDigests(t, got, [][]byte{other})
}

func TestStoreReferrersNoApi(t *testing.T) {
	root := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`)

	stub := stubRegistry{}
	stub.manifest("v1", root)

	_, err := storeReferrers(t.Context(), stub, "repo", "v1")
	if err == nil || !strings.Contains(err.Error(), "repo@"+digest(root)) ||
		!strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v, want a 404 naming repo@%s", err, digest(root))
	}
}

// referrerOf returns an artifact manifest whose subject is subject. The
// artifact type tells the manifests apart.
func referrerOf(subject []byte, subjectType, artifactType string) []byte {
	return fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,"artifactType":"application/%s",`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}],`+
			`"subject":{"mediaType":%q,"digest":%q,"size":%d}}`,
		mediaTypeImageManifest, strings.ReplaceAll(artifactType, " ", "-"),
		digest(testConfig), len(testConfig),
		digest(testLayer), len(testLayer),
		subjectType, digest(subject), len(subject),
	)
}

// multiPlatform is an image index of two platform manifests: the test
// manifest and one for linux/arm64.
type multiPlatform struct {
	platformConfig []byte
	platform       []byte
	index          []byte
}

func newMultiPlatform() multiPlatform {
	platformConfig := []byte(
		`{"architecture":"arm64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`,
	)
	platform := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		mediaTypeImageManifest,
		digest(platformConfig), len(platformConfig),
		digest(testLayer), len(testLayer),
	)
	index := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,"manifests":[`+
			`{"mediaType":%q,"digest":%q,"size":%d,"platform":{"architecture":"amd64","os":"linux"}},`+
			`{"mediaType":%q,"digest":%q,"size":%d,"platform":{"architecture":"arm64","os":"linux"}}]}`,
		ocispec.MediaTypeImageIndex,
		mediaTypeImageManifest, digest(testManifest()), len(testManifest()),
		mediaTypeImageManifest, digest(platform), len(platform),
	)

	return multiPlatform{platformConfig: platformConfig, platform: platform, index: index}
}

// seed pushes the image into repo of the registry at baseUrl and tags the
// index with tag.
func (m multiPlatform) seed(t *testing.T, baseUrl, repo, tag string) {
	t.Helper()

	pushBlob(t, baseUrl, repo, testConfig)
	pushBlob(t, baseUrl, repo, testLayer)
	pushBlob(t, baseUrl, repo, m.platformConfig)
	putRepoManifest(
		t,
		baseUrl,
		repo,
		digest(testManifest()),
		mediaTypeImageManifest,
		testManifest(),
	)
	putRepoManifest(t, baseUrl, repo, digest(m.platform), mediaTypeImageManifest, m.platform)
	putRepoManifest(t, baseUrl, repo, tag, ocispec.MediaTypeImageIndex, m.index)
}

func putManifest(t *testing.T, baseUrl, ref, mediaType string, body []byte) {
	t.Helper()

	putRepoManifest(t, baseUrl, testRepo, ref, mediaType, body)
}

func putRepoManifest(t *testing.T, baseUrl, repo, ref, mediaType string, body []byte) {
	t.Helper()

	resp, b := send(t, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+ref, mediaType, body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest %s: status %d, body %s", ref, resp.StatusCode, b)
	}
}

func assertDigests(t *testing.T, got []ocidigest.Digest, want [][]byte) {
	t.Helper()

	wantDigests := make([]ocidigest.Digest, 0, len(want))
	for _, m := range want {
		wantDigests = append(wantDigests, ocidigest.Digest(digest(m)))
	}

	if len(got) == 0 && len(wantDigests) == 0 {
		return
	}

	if !reflect.DeepEqual(got, wantDigests) {
		t.Errorf("referrers = %v, want %v", got, wantDigests)
	}
}

// stubRegistry answers the requests of a referrer walk for the repository
// "repo" from fixed responses, keyed by the request target. Any other
// request gets 404.
type stubRegistry map[string]stubResponse

type stubResponse struct {
	header http.Header
	body   []byte
}

func (s stubRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	resp, ok := s[r.URL.RequestURI()]
	if !ok {
		http.NotFound(w, r)
		return
	}

	maps.Copy(w.Header(), resp.header)

	_, _ = w.Write(resp.body)
}

func (s stubRegistry) manifest(ref string, body []byte) {
	s["/v2/repo/manifests/"+ref] = stubResponse{
		header: http.Header{"Docker-Content-Digest": {digest(body)}},
		body:   body,
	}
}

func (s stubRegistry) referrers(subject string, manifests ...[]byte) {
	s.referrersPage("/v2/repo/referrers/"+subject, "", manifests...)
}

func (s stubRegistry) referrersPage(target, link string, manifests ...[]byte) {
	index := ocispec.Index{
		SchemaVersion: 2,
		MediaType:     ocispec.MediaTypeImageIndex,
	}

	for _, m := range manifests {
		index.Manifests = append(index.Manifests, ocispec.Descriptor{
			MediaType: mediaTypeImageManifest,
			Digest:    ocidigest.Digest(digest(m)),
			Size:      int64(len(m)),
		})
	}

	body, err := json.Marshal(index)
	if err != nil {
		panic(err)
	}

	header := http.Header{"Content-Type": {ocispec.MediaTypeImageIndex}}
	if link != "" {
		header.Set("Link", link)
	}

	s[target] = stubResponse{header: header, body: body}
}
