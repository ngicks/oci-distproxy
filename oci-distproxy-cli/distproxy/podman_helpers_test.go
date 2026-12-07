package distproxy

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// deadProxyEnv points every proxy variable at a closed port, so a podman
// process that tries to reach a real registry fails visibly.
var deadProxyEnv = []string{
	"HTTPS_PROXY=http://127.0.0.1:9",
	"HTTP_PROXY=http://127.0.0.1:9",
	"https_proxy=http://127.0.0.1:9",
	"http_proxy=http://127.0.0.1:9",
	"NO_PROXY=127.0.0.1",
	"no_proxy=127.0.0.1",
}

// requirePodman skips the test unless podman runs on this machine.
func requirePodman(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not on PATH")
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "podman", "info").CombinedOutput(); err != nil {
		t.Skipf("podman info fails: %v\n%s", err, out)
	}
}

// testImageRef returns a reference below docker.io that no other test and no
// image of the user shares.
func testImageRef(t *testing.T, name string) string {
	t.Helper()

	return fmt.Sprintf(
		"docker.io/oci-distproxy-test/%s:p%d-%d",
		name,
		os.Getpid(),
		time.Now().UnixNano(),
	)
}

// removePodmanImage removes ref from the podman storage when the test ends.
func removePodmanImage(t *testing.T, ref string) {
	t.Helper()

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		if exec.CommandContext(ctx, "podman", "image", "exists", ref).Run() != nil {
			return
		}

		if out, err := exec.CommandContext(ctx, "podman", "rmi", ref).CombinedOutput(); err != nil {
			t.Errorf("podman rmi %s: %v\n%s", ref, err, out)
		}
	})
}

// podmanImageExists reports whether ref is in the podman storage.
func podmanImageExists(t *testing.T, ref string) bool {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	return exec.CommandContext(ctx, "podman", "image", "exists", ref).Run() == nil
}

// pushPodmanImage pushes an image podman can pull to the registry at
// baseUrl as ref, a <repository>:<tag> reference whose host has no port. The
// test image of pushImage has a layer that is no tar, which podman refuses.
func pushPodmanImage(t *testing.T, baseUrl, ref string) {
	t.Helper()

	i := strings.LastIndex(ref, ":")
	repo, tag := ref[:i], ref[i+1:]

	layer := tarLayer(t, ref)
	config := fmt.Appendf(nil,
		`{"architecture":%q,"os":"linux","config":{},`+
			`"rootfs":{"type":"layers","diff_ids":[%q]}}`,
		runtime.GOARCH, digest(layer),
	)

	pushBlob(t, baseUrl, repo, config)
	pushBlob(t, baseUrl, repo, layer)

	manifest := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		mediaTypeImageManifest,
		digest(config), len(config),
		digest(layer), len(layer),
	)

	resp, body := send(
		t, http.MethodPut, baseUrl+"/v2/"+repo+"/manifests/"+tag, mediaTypeImageManifest, manifest,
	)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest %s: status %d, body %s", ref, resp.StatusCode, body)
	}
}

// tarLayer is an uncompressed layer with one file holding content and one
// file of random text. The random file makes the layer and every image built
// on it unique, so that no image of a test shares its ID with an image the
// podman storage already holds.
func tarLayer(t *testing.T, content string) []byte {
	t.Helper()

	var buf bytes.Buffer

	tw := tar.NewWriter(&buf)

	for _, f := range [][2]string{{"ref", content}, {"nonce", rand.Text()}} {
		err := tw.WriteHeader(&tar.Header{
			Name:     f[0],
			Mode:     0o644,
			Size:     int64(len(f[1])),
			Typeflag: tar.TypeReg,
			ModTime:  time.Unix(0, 0),
		})
		if err == nil {
			_, err = tw.Write([]byte(f[1]))
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// podmanChildEnv is the environment of the parent with the dead proxy, and
// with conf as the only registries.conf when conf is not empty.
func podmanChildEnv(conf string) []string {
	var env []string

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CONTAINERS_REGISTRIES_CONF_OVERRIDE" || name == "CONTAINERS_REGISTRIES_CONF" {
			continue
		}

		env = append(env, kv)
	}

	env = append(env, deadProxyEnv...)

	if conf != "" {
		env = append(env, "CONTAINERS_REGISTRIES_CONF="+conf)
	}

	return env
}

// runPodmanWithConf runs podman with conf as its registries.conf and the
// dead proxy, bounded by timeout. It returns the combined output.
func runPodmanWithConf(
	t *testing.T,
	conf string,
	timeout time.Duration,
	args ...string,
) (string, time.Duration, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "podman", args...)
	cmd.Env = podmanChildEnv(conf)

	start := time.Now()
	out, err := cmd.CombinedOutput()

	return string(out), time.Since(start), err
}
