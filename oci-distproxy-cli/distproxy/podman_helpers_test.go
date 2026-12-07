package distproxy

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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

// requirePodman skips the test unless podman runs on this machine. It gives
// the test a private podman storage pool with isolatePodmanStorage before
// the first podman call, and returns the directory of the pool.
func requirePodman(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not on PATH")
	}

	pool := isolatePodmanStorage(t)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "podman", "info").CombinedOutput(); err != nil {
		t.Skipf("podman info fails: %v\n%s", err, out)
	}

	return pool
}

// isolatePodmanStorage points every podman of the test at a new storage pool
// in a temporary directory, and returns the directory. The test process
// carries the setting in its environment, so the podman that the wrapper
// starts inherits it without any change to the arguments of the wrapper.
//
// The pool uses the vfs driver, which needs neither fuse nor overlay, and no
// additional image store. A test can therefore neither read nor change the
// images of the user, including a read-only image store of the host.
//
// podman reads only the storage.conf that CONTAINERS_STORAGE_CONF names, in
// place of the files of the user and of the system. STORAGE_DRIVER and
// STORAGE_OPTS still apply on top of that file, and STORAGE_OPTS can add an
// additional image store, so both are unset.
//
// The pool lives below a short path from os.MkdirTemp. podman keeps lock
// files and container sockets in the run root, and a socket path is limited
// to about 100 bytes, which a t.TempDir path may exceed.
//
// The cleanup removes the directory itself. podman system reset would also
// remove directories of the engine configuration, such as its tmp_dir, which
// the pool shares with the podman of the user.
func isolatePodmanStorage(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "p")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := removePodmanPool(dir); err != nil {
			t.Errorf("remove the podman storage pool: %v", err)
		}
	})

	conf := filepath.Join(dir, "storage.conf")
	if err := os.WriteFile(conf, fmt.Appendf(nil,
		"[storage]\ndriver = \"vfs\"\ngraphroot = %q\nrunroot = %q\n",
		filepath.Join(dir, "root"), filepath.Join(dir, "run"),
	), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CONTAINERS_STORAGE_CONF", conf)

	for _, name := range []string{"STORAGE_DRIVER", "STORAGE_OPTS"} {
		// t.Setenv records the old value for the restore; it cannot unset.
		t.Setenv(name, "")

		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// removePodmanPool removes the pool directory of isolatePodmanStorage. A
// layer of the vfs driver keeps the modes of its tar entries, so a directory
// may lack the permission to list or to remove its entries. The test layers
// hold files of the user only, which a rootless podman maps to the user, so
// no entry needs podman unshare.
func removePodmanPool(dir string) error {
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return os.Chmod(path, 0o700)
		}

		return nil
	})
	if err != nil {
		return err
	}

	return os.RemoveAll(dir)
}

// testImageRef returns a reference below docker.io that no other test
// shares.
func testImageRef(t *testing.T, name string) string {
	t.Helper()

	return fmt.Sprintf(
		"docker.io/oci-distproxy-test/%s:p%d-%d",
		name,
		os.Getpid(),
		time.Now().UnixNano(),
	)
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
