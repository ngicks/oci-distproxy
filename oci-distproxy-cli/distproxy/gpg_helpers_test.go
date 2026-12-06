package distproxy

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
	"testing"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	// gpgTestKey and gpgOtherKey are fingerprints the fake skopeo signs and
	// verifies with.
	gpgTestKey  = "0123456789ABCDEF0123456789ABCDEF01234567"
	gpgOtherKey = "89ABCDEF0123456789ABCDEF0123456789ABCDEF"

	// gpgPortRef is a ref of a registry host with a port, and gpgPortRepo
	// its repository in a store.
	gpgPortRef  = "registry.corp:5000/team/app:v1"
	gpgPortRepo = "registry.corp_5000/team/app"
)

// gpgStore returns a store directory that holds the multi-platform image as
// testRepo:multi and as gpgPortRef.
func gpgStore(t *testing.T) (StoreConfig, multiPlatform) {
	t.Helper()

	store := StoreConfig{Dir: filepath.Join(t.TempDir(), "store"), Layout: "registry"}
	img := newMultiPlatform()

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	img.seed(t, "http://"+sess.Addr(), testRepo, "multi")
	img.seed(t, "http://"+sess.Addr(), gpgPortRepo, "v1")

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return store, img
}

// manifests returns the index and its two platform manifests in the order
// gpg sign handles them.
func (m multiPlatform) manifests() [][]byte {
	return [][]byte{m.index, testManifest(), m.platform}
}

// gpgTestConfig returns a config of store that runs the skopeo bin and
// signs with gpgTestKey.
func gpgTestConfig(store StoreConfig, bin string) Config {
	cfg := storeOnly(store)
	cfg.Skopeo.Bin = bin
	cfg.Gpg.Sign.Key = gpgTestKey

	return cfg
}

type gpgFunc func(ctx context.Context, cfg Config, run GpgRun) (int, error)

// runGpgTest runs f on refs and fails unless it returns wantCode and no
// error. It returns the report.
func runGpgTest(t *testing.T, f gpgFunc, cfg Config, refs []string, wantCode int) string {
	t.Helper()

	stderr := &lockedBuffer{}

	code, err := f(t.Context(), cfg, GpgRun{Refs: refs, Stdout: io.Discard, Stderr: stderr})
	if err != nil || code != wantCode {
		t.Fatalf("code = %d, err = %v; want %d; report:\n%s", code, err, wantCode, stderr)
	}

	return stderr.String()
}

// gpgSignatures returns the signature artifacts among the referrers of the
// manifest subject in repo of store.
func gpgSignatures(
	t *testing.T,
	store StoreConfig,
	repo string,
	subject []byte,
) []ocispec.Descriptor {
	t.Helper()

	sess := startTestSession(t, storeOnly(store), SessionOption{ReadOnly: true})
	defer sess.Close()

	descs, err := storeClient{h: sess.Handler(), repo: repo}.signatures(
		t.Context(), ocidigest.Digest(digest(subject)),
	)
	if err != nil {
		t.Fatal(err)
	}

	return descs
}

// fakeArgvs returns the arguments of every call of the fake skopeo.
func fakeArgvs(t *testing.T, out string) [][]string {
	t.Helper()

	n := fakeCalls(t, out)
	argvs := make([][]string, 0, n)

	for i := 1; i <= n; i++ {
		argvs = append(argvs, fakeArgvOf(t, out, "argv."+strconv.Itoa(i)))
	}

	return argvs
}

// manifestFile returns the name of the file gpg passes skopeo for m.
func manifestFile(m []byte) string {
	return "manifest-" + ocidigest.Digest(digest(m)).Encoded()
}
