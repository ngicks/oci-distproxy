package distproxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/hostalias"
	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// TestSkopeoCopyWithSkopeo copies a multi-platform image with nested
// referrers between stores of every layout through the real skopeo.
func TestSkopeoCopyWithSkopeo(t *testing.T) {
	requireSkopeo(t)

	tmp := t.TempDir()
	registryDir := filepath.Join(tmp, "registry")
	flatDir := filepath.Join(tmp, "flat")

	img := seedSkopeoImage(t, StoreConfig{Dir: registryDir, Layout: "registry"}, testRepo, "multi")

	// A second image that the copy of the missing ref below needs.
	seedSession := startTestSession(t, storeOnly(StoreConfig{Dir: registryDir}), SessionOption{})
	if resp, body := pushImage(
		t,
		"http://"+seedSession.Addr(),
		testRepo,
		"v1",
	); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	if err := seedSession.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := skopeoTestConfig(
		StoreConfig{Dir: registryDir, Layout: "registry"},
		StoreConfig{Dir: flatDir, Layout: "flat"},
	)

	t.Run("registry to flat", func(t *testing.T) {
		for range 2 {
			stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{Refs: []string{testRepo + ":multi"}}, 0)
			if !strings.Contains(stderr, "copy 1/1 "+testRepo+":multi") {
				t.Errorf("stderr:\n%s\nwant the progress line", stderr)
			}
		}

		img.assertCopied(t, StoreConfig{Dir: flatDir, Layout: "flat"}, testRepo)

		refset, err := os.ReadFile(filepath.Join(flatDir, "refset.json"))
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Contains(refset, []byte(`"`+testRepo+`:multi"`)) {
			t.Errorf("refset.json:\n%s\nwant the ref %s:multi", refset, testRepo)
		}
	})

	t.Run("by digest", func(t *testing.T) {
		destDir := filepath.Join(tmp, "by-digest")
		ref := testRepo + "@" + digest(img.index)

		stderr := runSkopeoCopy(t, skopeoTestConfig(
			StoreConfig{Dir: registryDir, Layout: "registry"},
			StoreConfig{Dir: destDir, Layout: "flat"},
		), SkopeoCopyRun{Refs: []string{ref}}, 0)

		if !strings.Contains(stderr, "copy 1/1 "+ref) {
			t.Errorf("stderr:\n%s\nwant the progress line", stderr)
		}

		img.assertCopied(t, StoreConfig{Dir: destDir, Layout: "flat"}, testRepo)
	})

	t.Run("all from flat to modified-oci", func(t *testing.T) {
		modDir := filepath.Join(tmp, "modified-oci")
		allCfg := skopeoTestConfig(
			StoreConfig{Dir: flatDir, Layout: "flat"},
			StoreConfig{Dir: modDir, Layout: "modified-oci"},
		)

		stderr := runSkopeoCopy(t, allCfg, SkopeoCopyRun{All: true}, 0)
		if !strings.Contains(stderr, "1 of 1 images copied") {
			t.Errorf("stderr:\n%s\nwant one image copied", stderr)
		}

		img.assertCopied(t, StoreConfig{Dir: modDir, Layout: "modified-oci"}, testRepo)
	})

	t.Run("all from registry refused", func(t *testing.T) {
		code, err := SkopeoCopy(t.Context(), cfg, SkopeoCopyRun{All: true})
		if err == nil || code != 0 ||
			!strings.Contains(err.Error(), "--all needs the source store layout") {
			t.Errorf("SkopeoCopy --all = %d, %v; want the refusal of the layout", code, err)
		}
	})

	t.Run("missing ref", func(t *testing.T) {
		destDir := filepath.Join(tmp, "missing")
		missing := "docker.io/library/none:v1"

		stderr := runSkopeoCopy(t, skopeoTestConfig(
			StoreConfig{Dir: registryDir, Layout: "registry"},
			StoreConfig{Dir: destDir, Layout: "flat"},
		), SkopeoCopyRun{Refs: []string{testRepo + ":multi", missing, testRepo + ":v1"}}, 1)

		if !strings.Contains(stderr, "skopeo copy: failed: "+missing+": skopeo exited with") ||
			!strings.Contains(stderr, "2 of 3 images copied, 1 failed") {
			t.Errorf("stderr:\n%s\nwant the failed ref and the count", stderr)
		}

		img.assertCopied(t, StoreConfig{Dir: destDir, Layout: "flat"}, testRepo)
		assertManifest(t, StoreConfig{Dir: destDir, Layout: "flat"}, testRepo, "v1", testManifest())
	})
}

// TestSkopeoCopyIndexReferrerWithSkopeo copies an image whose referrer is an
// image index of two manifests that nothing else references.
func TestSkopeoCopyIndexReferrerWithSkopeo(t *testing.T) {
	requireSkopeo(t)

	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	destDir := filepath.Join(tmp, "dest")

	children := [][]byte{artifactManifest("part one"), artifactManifest("part two")}
	indexReferrer := indexReferrerOf(testManifest(), children)

	sess := startTestSession(t, storeOnly(StoreConfig{Dir: srcDir}), SessionOption{})
	baseUrl := "http://" + sess.Addr()

	if resp, body := pushImage(t, baseUrl, testRepo, "v1"); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	for _, c := range children {
		putRepoManifest(t, baseUrl, testRepo, digest(c), mediaTypeImageManifest, c)
	}

	putRepoManifest(
		t, baseUrl, testRepo, digest(indexReferrer), ocispec.MediaTypeImageIndex, indexReferrer,
	)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	stderr := runSkopeoCopy(t, skopeoTestConfig(
		StoreConfig{Dir: srcDir, Layout: "registry"},
		StoreConfig{Dir: destDir, Layout: "flat"},
	), SkopeoCopyRun{Refs: []string{testRepo + ":v1"}}, 0)

	if !strings.Contains(stderr, "  referrer 1/1 "+digest(indexReferrer)) {
		t.Errorf("stderr:\n%s\nwant the copy of the index referrer", stderr)
	}

	dest := startTestSession(
		t, storeOnly(StoreConfig{Dir: destDir, Layout: "flat"}), SessionOption{ReadOnly: true},
	)

	for _, m := range slices.Concat([][]byte{indexReferrer}, children) {
		if got := readManifest(t, dest.Handler(), testRepo, digest(m)); !bytes.Equal(got, m) {
			t.Errorf("manifest %s@%s:\n%s\nwant\n%s", testRepo, digest(m), got, m)
		}
	}

	got, err := storeReferrers(t.Context(), dest.Handler(), testRepo, "v1")
	if err != nil {
		t.Fatal(err)
	}

	if want := []ocidigest.Digest{
		ocidigest.Digest(digest(indexReferrer)),
	}; !slices.Equal(
		got,
		want,
	) {
		t.Errorf("referrers of %s:v1 = %v, want %v", testRepo, got, want)
	}
}

// TestSkopeoCopyRemoteWithSkopeo copies from and to a session on localhost
// that plays a real remote registry.
func TestSkopeoCopyRemoteWithSkopeo(t *testing.T) {
	requireSkopeo(t)

	t.Run("remote source", func(t *testing.T) {
		remoteDir := filepath.Join(t.TempDir(), "remote")
		remote := startTestSession(t, storeOnly(StoreConfig{Dir: remoteDir}), SessionOption{})

		fx := newMultiPlatform()
		fx.seed(t, "http://"+remote.Addr(), "library/app", "v1")

		destDir := filepath.Join(t.TempDir(), "dest")
		cfg := skopeoTestConfig(StoreConfig{}, StoreConfig{Dir: destDir, Layout: "flat"})
		cfg.Copy.SrcRemote = true

		stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{
			Refs:    []string{remote.Addr() + "/library/app:v1"},
			Options: []string{"--src-tls-verify=false"},
		}, 0)

		if !strings.Contains(stderr, "referrers are not copied from a remote source") {
			t.Errorf("stderr:\n%s\nwant the referrers warning", stderr)
		}

		assertManifest(t, StoreConfig{Dir: destDir, Layout: "flat"},
			aliasRepo(t, remote.Addr(), "library/app"), "v1", fx.index)
	})

	t.Run("remote destination", func(t *testing.T) {
		remoteDir := filepath.Join(t.TempDir(), "remote")
		remote := startTestSession(t, storeOnly(StoreConfig{Dir: remoteDir}), SessionOption{})

		srcDir := filepath.Join(t.TempDir(), "src")
		img := seedSkopeoImage(t, StoreConfig{Dir: srcDir, Layout: "registry"},
			aliasRepo(t, remote.Addr(), "library/app"), "v1")

		cfg := skopeoTestConfig(StoreConfig{Dir: srcDir, Layout: "registry"}, StoreConfig{})
		cfg.Copy.DestRemote = true

		runSkopeoCopy(t, cfg, SkopeoCopyRun{
			Refs:    []string{remote.Addr() + "/library/app:v1"},
			Options: []string{"--dest-tls-verify=false"},
		}, 0)

		img.assertServed(t, remote.Handler(), "library/app")
	})
}

// requireSkopeo skips the test under -short and when skopeo is not on PATH.
// The dead proxy of deadProxyEnv reaches skopeo, so a copy that leaves the
// machine fails.
func requireSkopeo(t *testing.T) {
	t.Helper()

	if testing.Short() {
		t.Skip("runs the real skopeo")
	}

	if _, err := exec.LookPath("skopeo"); err != nil {
		t.Skip("skopeo is not on PATH")
	}

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
}

// skopeoImage is a multi-platform image with a referrer of its index, a
// referrer of that referrer and a referrer of one platform manifest.
type skopeoImage struct {
	multiPlatform
	ofIndex, ofOfIndex, ofPlatform []byte
}

// seedSkopeoImage writes a skopeoImage into repo of the store, tagged tag.
func seedSkopeoImage(t *testing.T, store StoreConfig, repo, tag string) skopeoImage {
	t.Helper()

	fx := newMultiPlatform()
	ofIndex := referrerOf(fx.index, ocispec.MediaTypeImageIndex, "signature of index")
	img := skopeoImage{
		multiPlatform: fx,
		ofIndex:       ofIndex,
		ofOfIndex:     referrerOf(ofIndex, mediaTypeImageManifest, "signature of signature"),
		ofPlatform:    referrerOf(fx.platform, mediaTypeImageManifest, "signature of platform"),
	}

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	baseUrl := "http://" + sess.Addr()

	fx.seed(t, baseUrl, repo, tag)

	for _, r := range [][]byte{img.ofIndex, img.ofOfIndex, img.ofPlatform} {
		putRepoManifest(t, baseUrl, repo, digest(r), mediaTypeImageManifest, r)
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return img
}

// artifactManifest returns an artifact manifest without subject. The
// artifact type tells the manifests apart.
func artifactManifest(artifactType string) []byte {
	return fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,"artifactType":"application/%s",`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		mediaTypeImageManifest, strings.ReplaceAll(artifactType, " ", "-"),
		digest(testConfig), len(testConfig),
		digest(testLayer), len(testLayer),
	)
}

// indexReferrerOf returns an image index of the manifests children whose
// subject is the image manifest subject.
func indexReferrerOf(subject []byte, children [][]byte) []byte {
	descriptors := make([]string, 0, len(children))
	for _, c := range children {
		descriptors = append(descriptors, fmt.Sprintf(
			`{"mediaType":%q,"digest":%q,"size":%d}`, mediaTypeImageManifest, digest(c), len(c),
		))
	}

	return fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,"artifactType":"application/index-referrer",`+
			`"manifests":[%s],"subject":{"mediaType":%q,"digest":%q,"size":%d}}`,
		ocispec.MediaTypeImageIndex, strings.Join(descriptors, ","),
		mediaTypeImageManifest, digest(subject), len(subject),
	)
}

// assertCopied checks every manifest of img in repo of store by digest, and
// that the referrers API of store lists the three referrers.
func (img skopeoImage) assertCopied(t *testing.T, store StoreConfig, repo string) {
	t.Helper()

	sess := startTestSession(t, storeOnly(store), SessionOption{ReadOnly: true})
	img.assertServed(t, sess.Handler(), repo)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
}

func (img skopeoImage) assertServed(t *testing.T, h http.Handler, repo string) {
	t.Helper()

	for _, m := range [][]byte{
		img.index, testManifest(), img.platform, img.ofIndex, img.ofOfIndex, img.ofPlatform,
	} {
		if got := readManifest(t, h, repo, digest(m)); !bytes.Equal(got, m) {
			t.Errorf("manifest %s@%s:\n%s\nwant\n%s", repo, digest(m), got, m)
		}
	}

	got, err := storeReferrers(t.Context(), h, repo, digest(img.index))
	if err != nil {
		t.Fatal(err)
	}

	want := []ocidigest.Digest{
		ocidigest.Digest(digest(img.ofIndex)),
		ocidigest.Digest(digest(img.ofOfIndex)),
		ocidigest.Digest(digest(img.ofPlatform)),
	}

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("referrers of %s = %v, want %v", repo, got, want)
	}
}

// assertManifest checks that store serves want as ref of repo.
func assertManifest(t *testing.T, store StoreConfig, repo, ref string, want []byte) {
	t.Helper()

	sess := startTestSession(t, storeOnly(store), SessionOption{ReadOnly: true})

	if got := readManifest(t, sess.Handler(), repo, ref); !bytes.Equal(got, want) {
		t.Errorf("manifest %s:%s:\n%s\nwant\n%s", repo, ref, got, want)
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
}

func readManifest(t *testing.T, h http.Handler, repo, ref string) []byte {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, "/v2/"+repo+"/manifests/"+ref, nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Accept", manifestAccept)

	resp := serveInMemory(h, req)
	if resp.statusCode() != http.StatusOK {
		t.Errorf("GET %s: status %d: %s", req.URL, resp.statusCode(), resp.body.String())
		return nil
	}

	return resp.body.Bytes()
}

// aliasRepo returns repo below the alias of host, as a store holds it.
func aliasRepo(t *testing.T, host, repo string) string {
	t.Helper()

	alias, err := hostalias.Alias(host)
	if err != nil {
		t.Fatal(err)
	}

	return alias + "/" + repo
}

// storeOnly returns the default config with store as its store.
func storeOnly(store StoreConfig) Config {
	cfg := DefaultConfig()

	if store.Layout == "" {
		store.Layout = "registry"
	}

	cfg.Store = store

	return cfg
}

func skopeoTestConfig(src, dest StoreConfig) Config {
	cfg := DefaultConfig()
	cfg.Copy.Src, cfg.Copy.Dest = src, dest

	return cfg
}

// runSkopeoCopy runs SkopeoCopy and fails unless it returns wantCode and no
// error. It returns the stderr of the run.
func runSkopeoCopy(t *testing.T, cfg Config, run SkopeoCopyRun, wantCode int) string {
	t.Helper()

	stderr := &lockedBuffer{}
	run.Stdout, run.Stderr = io.Discard, stderr

	code, err := SkopeoCopy(t.Context(), cfg, run)
	if err != nil || code != wantCode {
		t.Fatalf("SkopeoCopy = %d, %v; want %d; stderr:\n%s", code, err, wantCode, stderr)
	}

	return stderr.String()
}

// lockedBuffer is a buffer that the servers, the wrapper and skopeo write
// to at once.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}
