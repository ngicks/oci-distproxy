package distproxy

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// TestPodmanPullVerifyWithPodman pulls signed and unsigned images through the
// real podman with a signature check. skopeo signs with throwaway keys of a
// private GnuPG home. The dead proxy in the environment reaches podman, so a
// pull that leaves the machine fails.
func TestPodmanPullVerifyWithPodman(t *testing.T) {
	requireGpg(t)
	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	key := gpgGenerateKey(t, "verify <verify@example.invalid>", "")
	other := gpgGenerateKey(t, "other <other@example.invalid>", "")
	keysMade := time.Now()
	keyFile := gpgExport(t, key)

	store := StoreConfig{Dir: t.TempDir(), Layout: "registry"}

	signed := testImageRef(t, "verify-signed")
	unsigned := testImageRef(t, "verify-unsigned")
	foreign := testImageRef(t, "verify-other-key")
	// A default reject of the policy would refuse it, so its pull shows that
	// the empty scope of the policy covers every registry.
	otherHost := strings.Replace(testImageRef(t, "verify-other-host"), "docker.io/", "quay.io/", 1)
	// renamed is a second tag of the manifest of renamedSigned. The
	// signature names renamedSigned only.
	renamedSigned := testImageRef(t, "verify-renamed")
	renamed := renamedSigned + "-renamed"

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	base := "http://" + sess.Addr()

	indexDigest := pushPodmanIndex(t, base, signed)
	pushPodmanIndex(t, base, unsigned)
	pushPodmanIndex(t, base, foreign)
	pushPodmanIndex(t, base, otherHost)
	renamedIndex := pushPodmanIndexBody(t, base, renamedSigned)
	tagIndex(t, base, renamed, renamedIndex)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	repo, _, _ := strings.Cut(signed, ":")
	byDigest := repo + "@" + indexDigest

	waitUntilOld(t, keysMade)

	signCfg := storeOnly(store)
	signCfg.Gpg.Sign.Key = key
	runGpgTest(t, GpgSign, signCfg, []string{signed, otherHost, renamedSigned}, 0)

	signCfg.Gpg.Sign.Key = other
	runGpgTest(t, GpgSign, signCfg, []string{foreign}, 0)

	// Every pull below checks the signatures, the rejections included.
	waitUntilOld(t, time.Now())

	cfg := storeOnly(store)
	cfg.Podman.Verify = true
	cfg.Gpg.Verify.KeyFile = keyFile

	pull := func(t *testing.T, cfg Config, ref string) (int, string) {
		t.Helper()

		stderr := &lockedBuffer{}

		code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
			Refs: []string{ref}, Args: []string{"--quiet"}, Stdout: io.Discard, Stderr: stderr,
		})
		if err != nil {
			t.Fatalf("PodmanPull %s: %v", ref, err)
		}

		return code, stderr.String()
	}

	t.Run("signed", func(t *testing.T) {
		cfg := cfg
		bin, out := headerProbePodman(t)
		cfg.Podman.Bin = bin

		header := whileFakeRuns(t, out, signaturesHeader)

		if code, stderr := pull(t, cfg, signed); code != 0 {
			t.Fatalf("PodmanPull --verify %s = %d; stderr:\n%s", signed, code, stderr)
		}

		if got := <-header; got != "1" {
			t.Errorf("GET /v2/ while podman pull --verify runs: header %q, want 1", got)
		}

		if !podmanImageExists(t, signed) {
			t.Errorf("podman image exists %s: no", signed)
		}
	})

	t.Run("by digest", func(t *testing.T) {
		if code, stderr := pull(t, cfg, byDigest); code != 0 {
			t.Fatalf("PodmanPull --verify %s = %d; stderr:\n%s", byDigest, code, stderr)
		}
	})

	t.Run("unsigned", func(t *testing.T) {
		code, stderr := pull(t, cfg, unsigned)
		if code == 0 || !strings.Contains(stderr, "A signature was required") {
			t.Errorf("PodmanPull --verify %s = %d; stderr:\n%s\nwant the rejection", unsigned, code,
				stderr)
		}

		if podmanImageExists(t, unsigned) {
			t.Errorf("podman image exists %s after the rejection", unsigned)
		}
	})

	t.Run("unsigned with an accepting CONTAINERS_POLICY_JSON", func(t *testing.T) {
		cfg := cfg
		cfg.Podman.Bin = acceptingPolicyPodman(t)

		code, stderr := pull(t, cfg, unsigned)
		if code == 0 || !strings.Contains(stderr, "A signature was required") {
			t.Errorf("PodmanPull --verify %s = %d; stderr:\n%s\nwant the rejection", unsigned, code,
				stderr)
		}

		if podmanImageExists(t, unsigned) {
			t.Errorf("podman image exists %s after the rejection", unsigned)
		}
	})

	t.Run("signature of another ref", func(t *testing.T) {
		code, stderr := pull(t, cfg, renamed)
		if code == 0 ||
			!strings.Contains(
				stderr,
				`Signature for identity "`+renamedSigned+`" is not accepted`,
			) {
			t.Errorf("PodmanPull --verify %s = %d; stderr:\n%s\nwant the rejection", renamed, code,
				stderr)
		}

		if podmanImageExists(t, renamed) {
			t.Errorf("podman image exists %s after the rejection", renamed)
		}
	})

	t.Run("signed of another registry", func(t *testing.T) {
		if code, stderr := pull(t, cfg, otherHost); code != 0 {
			t.Fatalf("PodmanPull --verify %s = %d; stderr:\n%s", otherHost, code, stderr)
		}
	})

	t.Run("other key", func(t *testing.T) {
		// The key ID is the last 16 hex digits of the fingerprint. podman
		// prints it as a number, without leading zeros.
		keyId := strings.TrimLeft(strings.ToLower(other[len(other)-16:]), "0")
		want := "Key not found for key ID " + keyId + " in signature"

		code, stderr := pull(t, cfg, foreign)
		if code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("PodmanPull --verify %s = %d; stderr:\n%s\nwant the rejection", foreign, code,
				stderr)
		}
	})

	t.Run("unsigned without verify", func(t *testing.T) {
		cfg := cfg
		cfg.Podman.Verify = false
		bin, out := headerProbePodman(t)
		cfg.Podman.Bin = bin

		header := whileFakeRuns(t, out, signaturesHeader)

		if code, stderr := pull(t, cfg, unsigned); code != 0 {
			t.Fatalf("PodmanPull %s = %d; stderr:\n%s", unsigned, code, stderr)
		}

		if got := <-header; got != "" {
			t.Errorf("GET /v2/ while podman pull runs: header %q, want none", got)
		}
	})

	t.Run("push a verified image", func(t *testing.T) {
		if !podmanImageExists(t, signed) {
			t.Skip("the signed pull failed")
		}

		push := func(options ...string) (int, string) {
			t.Helper()

			dest := storeOnly(StoreConfig{Dir: t.TempDir(), Layout: "flat"})

			stderr := &lockedBuffer{}

			code, err := PodmanPush(t.Context(), dest, PodmanPushRun{
				Image: signed, Args: append(options, "--quiet"), Stdout: io.Discard, Stderr: stderr,
			})
			if err != nil {
				t.Fatalf("PodmanPush %s: %v", signed, err)
			}

			return code, stderr.String()
		}

		// The kept signatures make podman refuse the recompressing push.
		code, stderr := push("--remove-signatures=false")
		if code == 0 || !strings.Contains(stderr, "Would invalidate signatures") {
			t.Errorf("PodmanPush --remove-signatures=false %s = %d; stderr:\n%s\n"+
				"want the refusal of podman", signed, code, stderr)
		}

		if code, stderr := push(); code != 0 {
			t.Errorf("PodmanPush %s = %d; stderr:\n%s", signed, code, stderr)
		}
	})
}

// TestPodmanPullVerifyAllWithPodman pulls every tag of a flat store with a
// signature check through the real podman. The store holds one signed and
// one unsigned tag.
//
// The tags sort so that podman reaches the signed tag first. podman pulls
// it, then rejects the unsigned tag. The run exits with the non-zero code of
// podman, and the signed image stays in the podman storage.
func TestPodmanPullVerifyAllWithPodman(t *testing.T) {
	requireGpg(t)
	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	key := gpgGenerateKey(t, "verify <verify@example.invalid>", "")
	keyMade := time.Now()
	keyFile := gpgExport(t, key)

	store := StoreConfig{Dir: t.TempDir(), Layout: "flat"}

	base := testImageRef(t, "verify-all")
	signed, unsigned := base+"-1signed", base+"-2unsigned"

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	pushPodmanIndex(t, "http://"+sess.Addr(), signed)
	pushPodmanIndex(t, "http://"+sess.Addr(), unsigned)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	waitUntilOld(t, keyMade)

	signCfg := storeOnly(store)
	signCfg.Gpg.Sign.Key = key
	runGpgTest(t, GpgSign, signCfg, []string{signed}, 0)
	waitUntilOld(t, time.Now())

	cfg := storeOnly(store)
	cfg.Podman.Verify = true
	cfg.Gpg.Verify.KeyFile = keyFile

	stderr := &lockedBuffer{}

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
		All: true, Args: []string{"--quiet"}, Stdout: io.Discard, Stderr: stderr,
	})
	if err != nil {
		t.Fatalf("PodmanPull --all --verify: %v", err)
	}

	if code == 0 || !strings.Contains(stderr.String(), "A signature was required") {
		t.Errorf("PodmanPull --all --verify = %d; stderr:\n%s\nwant the rejection of %s",
			code, stderr, unsigned)
	}

	if !podmanImageExists(t, signed) {
		t.Errorf("podman image exists %s: no", signed)
	}

	if podmanImageExists(t, unsigned) {
		t.Errorf("podman image exists %s after the rejection", unsigned)
	}
}

// acceptingPolicyPodman returns a podman executable that runs the real
// podman with CONTAINERS_POLICY_JSON naming a policy that accepts every
// image. A run with a signature check then rejects an unsigned image only
// when podman reads the policy of --signature-policy.
func acceptingPolicyPodman(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	policy := filepath.Join(dir, "accept.json")
	bin := filepath.Join(dir, "podman")

	if err := os.WriteFile(
		policy, []byte(`{"default":[{"type":"insecureAcceptAnything"}]}`), 0o600,
	); err != nil {
		t.Fatal(err)
	}

	script := `#!/bin/sh
CONTAINERS_POLICY_JSON='` + policy + `'
export CONTAINERS_POLICY_JSON
exec podman "$@"
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	return bin
}

// tagIndex puts the image index index under ref, a <repository>:<tag>
// reference.
func tagIndex(t *testing.T, baseUrl, ref string, index []byte) {
	t.Helper()

	repo, tag, _ := strings.Cut(ref, ":")

	resp, body := send(t, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+tag,
		ocispec.MediaTypeImageIndex, index)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT index %s: status %d, body %s", ref, resp.StatusCode, body)
	}
}

// headerProbePodman returns a podman executable for whileFakeRuns. It runs
// the real podman, and holds a podman pull until $out.release exists, so the
// probe reaches the session of the run before podman ends.
func headerProbePodman(t *testing.T) (bin, out string) {
	t.Helper()

	dir := t.TempDir()
	out = filepath.Join(dir, "out")
	bin = filepath.Join(dir, "podman")

	script := `#!/bin/sh
out=` + "'" + out + "'" + `
if [ "$1" = pull ]; then
  cp "$CONTAINERS_REGISTRIES_CONF" "$out.conf.1"
  : > "$out.started"
  while [ ! -e "$out.release" ]; do sleep 0.05; done
fi
exec podman "$@"
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	return bin, out
}

// pushPodmanIndex pushes an image index as ref, a <repository>:<tag>
// reference, with an image podman can pull for the platform of the host and
// one for another architecture. It returns the digest of the index.
func pushPodmanIndex(t *testing.T, baseUrl, ref string) string {
	t.Helper()

	return digest(pushPodmanIndexBody(t, baseUrl, ref))
}

// pushPodmanIndexBody is pushPodmanIndex, and returns the index.
//
// The layer of the host image is gzip compressed. podman pushes an
// uncompressed layer of a signed image unchanged instead of compressing it,
// and refuses the recompression of a compressed one, which the push test
// relies on.
func pushPodmanIndexBody(t *testing.T, baseUrl, ref string) []byte {
	t.Helper()

	repo, tag, _ := strings.Cut(ref, ":")

	hostManifest := pushGzipImage(t, baseUrl, repo, ref)
	hostDigest, hostSize := digest(hostManifest), len(hostManifest)

	otherArch := "arm64"
	if runtime.GOARCH == otherArch {
		otherArch = "amd64"
	}

	config := fmt.Appendf(nil,
		`{"architecture":%q,"os":"linux","config":{},"rootfs":{"type":"layers","diff_ids":[]}}`,
		otherArch,
	)
	pushBlob(t, baseUrl, repo, config)

	manifest := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[]}`,
		mediaTypeImageManifest, digest(config), len(config),
	)

	resp, body := send(t, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+digest(manifest),
		mediaTypeImageManifest, manifest)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest of %s: status %d, body %s", otherArch, resp.StatusCode, body)
	}

	index := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,"manifests":[`+
			`{"mediaType":%q,"digest":%q,"size":%d,"platform":{"architecture":%q,"os":"linux"}},`+
			`{"mediaType":%q,"digest":%q,"size":%d,"platform":{"architecture":%q,"os":"linux"}}]}`,
		ocispec.MediaTypeImageIndex,
		mediaTypeImageManifest, hostDigest, hostSize, runtime.GOARCH,
		mediaTypeImageManifest, digest(manifest), len(manifest), otherArch,
	)

	resp, body = send(t, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+tag,
		ocispec.MediaTypeImageIndex, index)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT index %s: status %d, body %s", ref, resp.StatusCode, body)
	}

	return index
}

// pushGzipImage pushes an image for the platform of the host with one gzip
// layer that holds content, and returns its manifest. The manifest has no
// tag.
func pushGzipImage(t *testing.T, baseUrl, repo, content string) []byte {
	t.Helper()

	diff := tarLayer(t, content)

	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(diff); err != nil {
		t.Fatal(err)
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	layer := buf.Bytes()

	config := fmt.Appendf(nil,
		`{"architecture":%q,"os":"linux","config":{},`+
			`"rootfs":{"type":"layers","diff_ids":[%q]}}`,
		runtime.GOARCH, digest(diff),
	)

	pushBlob(t, baseUrl, repo, config)
	pushBlob(t, baseUrl, repo, layer)

	manifest := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":%q,"digest":%q,"size":%d},`+
			`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
		mediaTypeImageManifest,
		ocispec.MediaTypeImageConfig, digest(config), len(config),
		ocispec.MediaTypeImageLayerGzip, digest(layer), len(layer),
	)

	resp, body := send(t, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+digest(manifest),
		mediaTypeImageManifest, manifest)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest of %s: status %d, body %s", repo, resp.StatusCode, body)
	}

	return manifest
}
