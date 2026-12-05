package distproxy

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestPodmanPullWithPodman pulls through the real podman. The dead proxy in
// the environment reaches podman, so a pull that leaves the machine fails.
func TestPodmanPullWithPodman(t *testing.T) {
	requirePodman(t)

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"

	tagged := []string{testImageRef(t, "pull-a"), testImageRef(t, "pull-a")}
	byDigest := testImageRef(t, "pull-d")

	sess := startTestSession(t, cfg, SessionOption{})
	base := "http://" + sess.Addr()

	for _, ref := range append([]string{byDigest}, tagged...) {
		pushPodmanImage(t, base, ref)
		removePodmanImage(t, ref)
	}

	repo, tag, _ := strings.Cut(byDigest, ":")

	resp, _ := send(t, http.MethodHead, base+"/v2/"+repo+"/manifests/"+tag, "", nil)
	digestRef := repo + "@" + resp.Header.Get("Docker-Content-Digest")

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	// The cleanup of the digest ref runs after the cleanup of the tags.
	removePodmanImage(t, digestRef)

	pull := func(run PodmanPullRun) (int, string) {
		t.Helper()

		var stderr strings.Builder

		run.Args = append(run.Args, "--quiet")
		run.Stdout, run.Stderr = io.Discard, &stderr

		code, err := PodmanPull(t.Context(), cfg, run)
		if err != nil {
			t.Fatalf("PodmanPull %v: %v", run.Refs, err)
		}

		return code, stderr.String()
	}

	if code, stderr := pull(PodmanPullRun{Refs: tagged[:1]}); code != 0 {
		t.Fatalf("PodmanPull %s = %d; stderr:\n%s", tagged[0], code, stderr)
	}

	if !podmanImageExists(t, tagged[0]) {
		t.Errorf("podman image exists %s: no, want the original name", tagged[0])
	}

	if code, stderr := pull(PodmanPullRun{Refs: []string{digestRef}}); code != 0 {
		t.Fatalf("PodmanPull %s = %d; stderr:\n%s", digestRef, code, stderr)
	}

	if !podmanImageExists(t, digestRef) {
		t.Errorf("podman image exists %s: no", digestRef)
	}

	if code, stderr := pull(PodmanPullRun{All: true}); code != 0 {
		t.Fatalf("PodmanPull --all = %d; stderr:\n%s", code, stderr)
	}

	for _, ref := range append([]string{byDigest}, tagged...) {
		if !podmanImageExists(t, ref) {
			t.Errorf("podman image exists %s after --all: no", ref)
		}
	}

	missing := "docker.io/oci-distproxy-test/none:v1"
	start := time.Now()

	if code, _ := pull(PodmanPullRun{Refs: []string{missing}}); code == 0 {
		t.Errorf("PodmanPull %s = 0, want the exit code of podman", missing)
	}

	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("PodmanPull %s took %s, want a refusal without network", missing, took)
	}
}
