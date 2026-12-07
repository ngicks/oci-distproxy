package distproxy

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPodmanStorageIsolated checks that requirePodman gives podman a private
// storage pool: a graph root and a run root inside the pool, the vfs driver,
// no driver option and so no additional image store, and no image before the
// test imports one. The imported image lands in the pool.
func TestPodmanStorageIsolated(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the real podman")
	}

	pool := requirePodman(t)

	var info podmanInfo

	out := podmanOutput(t, "info", "--format", "json")
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatal(err)
	}

	store := info.Store
	if store.GraphRoot != filepath.Join(pool, "root") ||
		store.RunRoot != filepath.Join(pool, "run") ||
		store.GraphDriverName != "vfs" ||
		len(store.GraphOptions) != 0 ||
		store.ImageStore.Number != 0 {
		t.Fatalf("podman store = %+v, want the vfs pool below %s without options and images",
			store, pool)
	}

	if ids := podmanOutput(t, "images", "--all", "--quiet"); ids != "" {
		t.Errorf("podman images in a new pool:\n%s\nwant none", ids)
	}

	if absent := "docker.io/oci-distproxy-test/absent:v1"; podmanImageExists(t, absent) {
		t.Errorf("podman image exists %s: yes, want no", absent)
	}

	ref := testImageRef(t, "isolated")
	importPodmanImage(t, ref, "isolated image")

	id := strings.TrimSpace(podmanOutput(t, "images", "--all", "--quiet", "--no-trunc"))
	id = strings.TrimPrefix(id, "sha256:")

	images, err := os.ReadFile(filepath.Join(pool, "root", "vfs-images", "images.json"))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(id, "\n") || !strings.Contains(string(images), id) {
		t.Errorf("podman images after the import:\n%s\nwant one image recorded in the pool", id)
	}
}

// podmanInfo is the part of podman info --format json the isolation test
// reads.
type podmanInfo struct {
	Store podmanStoreInfo `json:"store"`
}

type podmanStoreInfo struct {
	GraphRoot       string               `json:"graphRoot"`
	RunRoot         string               `json:"runRoot"`
	GraphDriverName string               `json:"graphDriverName"`
	GraphOptions    map[string]any       `json:"graphOptions"`
	ImageStore      podmanImageStoreInfo `json:"imageStore"`
}

type podmanImageStoreInfo struct {
	Number int `json:"number"`
}

// podmanOutput runs the real podman with args and returns its standard
// output. It fails the test on an error.
func podmanOutput(t *testing.T, args ...string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	out, err := exec.CommandContext(ctx, "podman", args...).Output()
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("podman %q: %v\n%s", args, err, exitErr.Stderr)
		}

		t.Fatalf("podman %q: %v", args, err)
	}

	return string(out)
}
