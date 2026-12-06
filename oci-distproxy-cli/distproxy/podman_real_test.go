package distproxy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRunPodmanWithPodman runs the real podman through RunPodman. The dead
// proxy in the environment of the test reaches podman, so a pull that leaves
// the machine fails.
func TestRunPodmanWithPodman(t *testing.T) {
	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"

	ref := testImageRef(t, "runpodman")

	sess := startTestSession(t, cfg, SessionOption{})
	pushPodmanImage(t, "http://"+sess.Addr(), ref)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	before := containersConfigSnapshot(t)

	removePodmanImage(t, ref)

	var stderr strings.Builder

	code, err := RunPodman(t.Context(), cfg, PodmanRun{
		Args:     []string{"pull", "--quiet", ref},
		ReadOnly: true,
		Stdout:   io.Discard,
		Stderr:   &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("RunPodman pull %s = %d, %v; stderr:\n%s", ref, code, err, stderr.String())
	}

	if !podmanImageExists(t, ref) {
		t.Errorf("podman image exists %s: no, want the original name", ref)
	}

	missing := "ghcr.io/oci-distproxy-test/none:v1"

	stderr.Reset()

	start := time.Now()

	code, err = RunPodman(t.Context(), cfg, PodmanRun{
		Args:   []string{"pull", missing},
		Stdout: io.Discard,
		Stderr: &stderr,
	})
	if err != nil || code == 0 {
		t.Errorf("RunPodman pull %s = %d, %v; want the exit code of podman", missing, code, err)
	}

	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("RunPodman pull %s took %s, want a refusal without network", missing, took)
	}

	if !strings.Contains(stderr.String(), "is blocked") {
		t.Errorf("stderr of podman:\n%s\nwant the refusal of the block", stderr.String())
	}

	if after := containersConfigSnapshot(t); !slices.Equal(before, after) {
		t.Errorf(
			"the podman configuration of the user changed:\nbefore %q\nafter  %q",
			before,
			after,
		)
	}
}

// containersConfigSnapshot lists every file below the podman configuration
// directory of the user with its size and modification time.
func containersConfigSnapshot(t *testing.T) []string {
	t.Helper()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}

	root := filepath.Join(home, ".config", "containers")

	var entries []string

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		entries = append(entries, fmt.Sprintf("%s %d %s", path, info.Size(), info.ModTime()))

		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	return entries
}
