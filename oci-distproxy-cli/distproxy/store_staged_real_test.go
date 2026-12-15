package distproxy

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestPodmanStagedStoreWithPodman pushes an image through the real podman
// into the staged store and pulls it back, with no store configured.
func TestPodmanStagedStoreWithPodman(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	cfg := DefaultConfig()
	ref := testImageRef(t, "staged")

	importPodmanImage(t, ref, "staged image")

	code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
		Image: ref, Args: []string{"--quiet"}, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPush %s = %d, %v", ref, code, err)
	}

	if _, err := os.Stat(filepath.Join(cache, "oci-distproxy", "store", "docker")); err != nil {
		t.Errorf("staged store holds no registry layout: %v", err)
	}

	podman(t, "rmi", ref)

	code, err = PodmanPull(t.Context(), cfg, PodmanPullRun{
		Refs: []string{ref}, Args: []string{"--quiet"}, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil || code != 0 || !podmanImageExists(t, ref) {
		t.Errorf("PodmanPull of the pushed %s = %d, %v", ref, code, err)
	}
}
