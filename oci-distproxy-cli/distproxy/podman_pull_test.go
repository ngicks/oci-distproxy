package distproxy

import (
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/podmanconf"
)

func TestPodmanPullFake(t *testing.T) {
	tmp := isolateTempDir(t)
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = multiHostStore(t)
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	refs := []string{
		"quay.io/x/y:1",
		"docker.io/library/ubuntu@sha256:" + strings.Repeat("a", 64),
		"docker.io/ubuntu",
	}
	options := []string{"--platform", "linux/arm64", "--quiet"}

	upload := whileFakeRuns(t, out, func(addr string) string {
		return postUpload(addr)
	})

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
		Refs: refs, Args: options, Stderr: io.Discard,
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPull = %d, %v", code, err)
	}

	if got := <-upload; got != strconv.Itoa(http.StatusMethodNotAllowed) {
		t.Errorf("POST upload while podman pull runs: %s, want status 405", got)
	}

	want := slices.Concat([]string{"pull"}, options, refs)
	if got := fakeArgv(t, out); !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}

	conf := fakeRecord(t, out, "conf")
	addr := confAddr(t, conf)

	wantConf, err := podmanconf.Registries(
		addr, []string{"docker.io", "ghcr.io", "localhost", "quay.io"},
	)
	if err != nil {
		t.Fatal(err)
	}

	if conf != wantConf {
		t.Errorf("registries.conf redirects other hosts than the store and the refs:\n%s", conf)
	}

	if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
		t.Errorf("directories of registries.conf after PodmanPull: %v", dirs)
	}

	t.Setenv("FAKE_PODMAN_EXIT", "3")

	code, err = PodmanPull(t.Context(), cfg, PodmanPullRun{Refs: refs[:1], Stderr: io.Discard})
	if err != nil || code != 3 {
		t.Errorf("PodmanPull with podman exiting 3 = %d, %v; want 3, nil", code, err)
	}
}

func TestPodmanPullRefused(t *testing.T) {
	for _, tc := range []struct {
		name   string
		layout string
		run    PodmanPullRun
		want   string
	}{
		{"short name", "flat", PodmanPullRun{Refs: []string{"ubuntu"}}, "no registry host"},
		{"no host", "flat", PodmanPullRun{Refs: []string{"library/ubuntu"}}, "no registry host"},
		{"short tag", "flat", PodmanPullRun{Refs: []string{"ubuntu:24.04"}}, "no registry host"},
		{
			"ipv6", "flat", PodmanPullRun{Refs: []string{"[::1]:5000/x:1"}},
			"an IPv6 registry host is not supported",
		},
		{
			"transport", "flat", PodmanPullRun{Refs: []string{"docker://docker.io/x/y:1"}},
			"transport prefix",
		},
		{"invalid", "flat", PodmanPullRun{Refs: []string{"docker.io/X/y"}}, "invalid image ref"},
		{"nothing", "flat", PodmanPullRun{}, "no image ref"},
		{
			"all with refs", "flat",
			PodmanPullRun{All: true, Refs: []string{"docker.io/x/y:1"}}, "--all takes no image ref",
		},
		{"all on registry", "registry", PodmanPullRun{All: true}, `layout is "registry"`},
		{
			"all with all-tags", "flat",
			PodmanPullRun{All: true, Args: []string{"-a"}}, "--all pulls every tag",
		},
		{
			"all-tags with tag", "flat",
			PodmanPullRun{Refs: []string{"docker.io/x/y:1"}, Args: []string{"--all-tags"}},
			"without tag and digest",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := isolateTempDir(t)
			bin, out := fakePodman(t)

			cfg := DefaultConfig()
			cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
			cfg.Store.Layout = tc.layout
			cfg.Podman.Bin = bin

			code, err := PodmanPull(t.Context(), cfg, tc.run)
			if err == nil || code != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("PodmanPull = %d, %v; want an error with %q", code, err, tc.want)
			}

			for _, ref := range tc.run.Refs {
				if err != nil && tc.want != "no image ref" && !strings.Contains(err.Error(), ref) {
					t.Errorf("error %v does not name the ref %q", err, ref)
				}
			}

			if n := fakeCalls(t, out); n != 0 {
				t.Errorf("podman ran %d times", n)
			}

			if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
				t.Errorf("directories of registries.conf: %v", dirs)
			}
		})
	}
}

func TestPullBatches(t *testing.T) {
	refs := []string{"a.io/x:1", "a.io/x:2", strings.Repeat("b", 40), "a.io/x:3"}

	got := pullBatches([]string{"-q"}, refs, pullBatchLimit{refs: 10, bytes: 30})

	want := [][]string{
		{"pull", "-q", "a.io/x:1", "a.io/x:2"},
		{"pull", "-q", strings.Repeat("b", 40)},
		{"pull", "-q", "a.io/x:3"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("pullBatches = %q, want %q", got, want)
	}
}

// postUpload starts a blob upload at the registry at addr and returns the
// status code or the error. It takes no testing.T, so it runs in any
// goroutine.
func postUpload(addr string) string {
	resp, err := testClient.Post(
		"http://"+addr+"/v2/docker.io/library/x/blobs/uploads/", "", nil,
	)
	if err != nil {
		return err.Error()
	}

	_ = resp.Body.Close()

	return strconv.Itoa(resp.StatusCode)
}
