package commands

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The helpers of this file run the real podman on a private storage pool.
// They are the helpers of the real podman tests of package distproxy, which
// a test of this package cannot import.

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
// the first podman call, and sets the dead proxy of deadProxyEnv.
func requirePodman(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not on PATH")
	}

	isolatePodmanStorage(t)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "podman", "info").CombinedOutput(); err != nil {
		t.Skipf("podman info fails: %v\n%s", err, out)
	}

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
}

// isolatePodmanStorage points every podman of the test at a new storage pool
// with the vfs driver in a temporary directory. podman reads only the
// storage.conf that CONTAINERS_STORAGE_CONF names, and STORAGE_DRIVER and
// STORAGE_OPTS, which apply on top of it, are unset. The pool lives below a
// short path, because podman keeps sockets in the run root.
func isolatePodmanStorage(t *testing.T) {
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
}

// removePodmanPool removes the pool directory of isolatePodmanStorage. A
// layer of the vfs driver keeps the modes of its tar entries, so a directory
// may lack the permission to list or to remove its entries.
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
func testImageRef(name string) string {
	return fmt.Sprintf(
		"docker.io/oci-distproxy-test/%s:p%d-%d", name, os.Getpid(), time.Now().UnixNano(),
	)
}

// importPodmanImage imports a layer with one file holding content and one
// file of random text into the podman storage as ref, without network.
func importPodmanImage(t *testing.T, ref, content string) {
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

	name := filepath.Join(t.TempDir(), "layer.tar")
	if err := os.WriteFile(name, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	podman(t, "import", "--quiet", name, ref)
}

// podman runs the real podman with args and fails the test on an error.
func podman(t *testing.T, args ...string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "podman", args...).CombinedOutput(); err != nil {
		t.Fatalf("podman %q: %v\n%s", args, err, out)
	}
}

// podmanImageExists reports whether ref is in the podman storage.
func podmanImageExists(t *testing.T, ref string) bool {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	return exec.CommandContext(ctx, "podman", "image", "exists", ref).Run() == nil
}
