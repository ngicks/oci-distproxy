package distproxy

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestPodmanAliasWithPodman pushes and pulls an image of a registry host
// with a port through the real podman. The dead proxy in the environment
// reaches podman, so a push or pull that leaves the machine fails.
func TestPodmanAliasWithPodman(t *testing.T) {
	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"

	const repo = "registry.corp:5000/oci-distproxy-test/alias"

	ref := fmt.Sprintf("%s:p%d-%d", repo, os.Getpid(), time.Now().UnixNano())

	removePodmanImage(t, ref)
	importPodmanImage(t, ref, "alias image")

	var stderr strings.Builder

	code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
		Image: ref, Args: []string{"--quiet"}, Stdout: io.Discard, Stderr: &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPush %s = %d, %v; stderr:\n%s", ref, code, err, stderr.String())
	}

	sess := startTestSession(t, cfg, SessionOption{ReadOnly: true})

	repos, err := storeRepositories(t.Context(), sess.Handler())
	if err != nil {
		t.Fatal(err)
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	if want := "registry.corp_5000/oci-distproxy-test/alias"; !slices.Equal(repos, []string{want}) {
		t.Errorf("catalog of the store = %q, want %q", repos, want)
	}

	for _, run := range []PodmanPullRun{{Refs: []string{ref}}, {All: true}} {
		podman(t, "rmi", ref)

		stderr.Reset()

		run.Args, run.Stdout, run.Stderr = []string{"--quiet"}, io.Discard, &stderr

		code, err := PodmanPull(t.Context(), cfg, run)
		if err != nil || code != 0 {
			t.Fatalf("PodmanPull %+v = %d, %v; stderr:\n%s", run.Refs, code, err, stderr.String())
		}

		if !podmanImageExists(t, ref) {
			t.Errorf(
				"podman image exists %s after PodmanPull %q (all %t): no",
				ref,
				run.Refs,
				run.All,
			)
		}
	}
}
