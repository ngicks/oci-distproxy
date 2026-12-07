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
	keyFile := gpgExport(t, key)

	store := StoreConfig{Dir: t.TempDir(), Layout: "registry"}

	signed := testImageRef(t, "verify-signed")
	unsigned := testImageRef(t, "verify-unsigned")
	foreign := testImageRef(t, "verify-other-key")
	// A default reject of the policy would refuse it, so its pull shows that
	// the empty scope of the policy covers every registry.
	otherHost := strings.Replace(testImageRef(t, "verify-other-host"), "docker.io/", "quay.io/", 1)

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	base := "http://" + sess.Addr()

	indexDigest := pushPodmanIndex(t, base, signed)
	pushPodmanIndex(t, base, unsigned)
	pushPodmanIndex(t, base, foreign)
	pushPodmanIndex(t, base, otherHost)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	repo, _, _ := strings.Cut(signed, ":")
	byDigest := repo + "@" + indexDigest

	for _, ref := range []string{signed, unsigned, foreign, otherHost} {
		removePodmanImage(t, ref)
	}

	// The cleanup of the digest ref runs after the cleanup of the tag.
	removePodmanImage(t, byDigest)

	signCfg := storeOnly(store)
	signCfg.Gpg.Sign.Key = key
	runGpgTest(t, GpgSign, signCfg, []string{signed, otherHost}, 0)

	signCfg.Gpg.Sign.Key = other
	runGpgTest(t, GpgSign, signCfg, []string{foreign}, 0)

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

	t.Run("signed of another registry", func(t *testing.T) {
		if code, stderr := pull(t, cfg, otherHost); code != 0 {
			t.Fatalf("PodmanPull --verify %s = %d; stderr:\n%s", otherHost, code, stderr)
		}
	})

	t.Run("other key", func(t *testing.T) {
		code, stderr := pull(t, cfg, foreign)
		if code == 0 || !strings.Contains(stderr, "Key not found") {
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
//
// The layer of the host image is gzip compressed. podman pushes an
// uncompressed layer of a signed image unchanged instead of compressing it,
// and refuses the recompression of a compressed one, which the push test
// relies on.
func pushPodmanIndex(t *testing.T, baseUrl, ref string) string {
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

	return digest(index)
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
