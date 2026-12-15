package distproxy

import (
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestPodmanPullAll(t *testing.T) {
	for _, layout := range []string{"flat", "modified-oci"} {
		t.Run(layout, func(t *testing.T) {
			bin, out := fakePodman(t)

			cfg := DefaultConfig()
			cfg.Store.Dir = taggedStore(t, layout)
			cfg.Store.Layout = layout
			cfg.Podman.Bin = bin

			code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
				All: true, Args: []string{"--quiet"}, Stderr: io.Discard,
			})
			if err != nil || code != 0 {
				t.Fatalf("PodmanPull --all = %d, %v", code, err)
			}

			want := []string{
				"pull", "--quiet",
				"docker.io/library/a:v1", "docker.io/library/a:v2", "ghcr.io/o/b:x",
			}
			if got := fakeArgv(t, out); !slices.Equal(got, want) {
				t.Errorf("argv = %q, want %q", got, want)
			}
		})
	}
}

func TestPodmanPullAllEmpty(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	var stderr strings.Builder

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{All: true, Stderr: &stderr})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPull --all on an empty store = %d, %v; want 0, nil", code, err)
	}

	if !strings.Contains(stderr.String(), "no image to pull") {
		t.Errorf("stderr = %q, want the notice", stderr.String())
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("podman ran %d times on an empty store", n)
	}
}

func TestPodmanPullBatches(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = taggedStore(t, "flat")
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	limit := pullBatchLimit{refs: 2, bytes: 1 << 20}
	run := PodmanPullRun{All: true, Args: []string{"-q"}, Stderr: io.Discard}

	code, err := podmanPull(t.Context(), cfg, run, limit, 0)
	if err != nil || code != 0 {
		t.Fatalf("podmanPull = %d, %v", code, err)
	}

	if n := fakeCalls(t, out); n != 2 {
		t.Fatalf("podman ran %d times, want 2", n)
	}

	for i, want := range [][]string{
		{"pull", "-q", "docker.io/library/a:v1", "docker.io/library/a:v2"},
		{"pull", "-q", "ghcr.io/o/b:x"},
	} {
		if got := fakeArgvOf(t, out, "argv."+strconv.Itoa(i+1)); !slices.Equal(got, want) {
			t.Errorf("argv of run %d = %q, want %q", i+1, got, want)
		}
	}

	if fakeRecord(t, out, "conf.1") != fakeRecord(t, out, "conf.2") {
		t.Error("the runs got different registries.conf files")
	}

	if err := os.Remove(out + ".count"); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FAKE_PODMAN_FAIL_CALL", "1")

	code, err = podmanPull(t.Context(), cfg, run, limit, 0)
	if err != nil || code != 9 {
		t.Errorf("podmanPull with a failing first run = %d, %v; want 9, nil", code, err)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("podman ran %d times after the first run failed, want 1", n)
	}
}

func TestPodmanPullAllTags(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = taggedStore(t, "flat")
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
		Refs:   []string{"docker.io/a", "ghcr.io/o/b"},
		Args:   []string{"-a", "--quiet", "--all-tags=false", "--all-tags=true"},
		Stderr: io.Discard,
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPull --all-tags = %d, %v", code, err)
	}

	want := []string{
		"pull", "--quiet", "docker.io/library/a:v1", "docker.io/library/a:v2", "ghcr.io/o/b:x",
	}
	if got := fakeArgv(t, out); !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}

	for _, repo := range []string{"ghcr.io/o/untagged", "ghcr.io/o/absent"} {
		code, err = PodmanPull(t.Context(), cfg, PodmanPullRun{
			Refs: []string{repo}, Args: []string{"--all-tags"}, Stderr: io.Discard,
		})
		if err == nil || code != 0 || !strings.Contains(err.Error(), "no tag of "+repo) {
			t.Errorf("PodmanPull --all-tags %s = %d, %v; want an error naming it", repo, code, err)
		}
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("podman ran %d times, want once", n)
	}
}

// taggedStore returns a store directory of layout with the tags v1 and v2
// of docker.io/library/a, the tag x of ghcr.io/o/b, a manifest without a tag
// in ghcr.io/o/untagged and the tag v1 of library/plain, which names no
// registry host.
func taggedStore(t *testing.T, layout string) string {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = layout

	sess := startTestSession(t, cfg, SessionOption{})
	base := "http://" + sess.Addr()

	for _, ref := range [][2]string{
		{"docker.io/library/a", "v1"}, {"docker.io/library/a", "v2"},
		{"ghcr.io/o/b", "x"}, {"library/plain", "v1"},
		{"ghcr.io/o/untagged", digest(testManifest())},
	} {
		resp, body := pushImage(t, base, ref[0], ref[1])
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf(
				"PUT manifest %s:%s: status %d, body %s",
				ref[0],
				ref[1],
				resp.StatusCode,
				body,
			)
		}
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return cfg.Store.Dir
}
