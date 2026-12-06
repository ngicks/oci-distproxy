package distproxy

import (
	"os/exec"
	"strings"
	"testing"
)

// TestPodmanRemoteCheckWithPodman runs the remote check against the real
// podman. A CONTAINER_HOST that names no socket makes podman a remote client
// that cannot answer, which the wrapper refuses.
func TestPodmanRemoteCheckWithPodman(t *testing.T) {
	requirePodman(t)

	bin, err := exec.LookPath("podman")
	if err != nil {
		t.Fatal(err)
	}

	if err := checkPodmanLocal(t.Context(), bin, podmanInfoTimeout); err != nil {
		t.Fatalf("checkPodmanLocal with the local podman = %v, want nil", err)
	}

	t.Setenv("CONTAINER_HOST", "unix:///nonexistent")

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()

	_, err = RunPodman(t.Context(), cfg, PodmanRun{Args: []string{"version"}})
	if err == nil || !strings.Contains(err.Error(), "cannot confirm that podman runs locally") {
		t.Errorf("RunPodman with CONTAINER_HOST=unix:///nonexistent = %v, want the refusal", err)
	}
}
