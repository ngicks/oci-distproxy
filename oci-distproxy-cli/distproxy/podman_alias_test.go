package distproxy

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPodmanAliasStoreHosts(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = aliasStore(t)
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	code, err := RunPodman(t.Context(), cfg, PodmanRun{
		Args: []string{"images"}, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil || code != 0 {
		t.Fatalf("RunPodman = %d, %v", code, err)
	}

	conf := fakeRecord(t, out, "conf")
	addr := confAddr(t, conf)

	wantRedirect(t, conf, addr, "docker.io", "docker.io")
	wantRedirect(t, conf, addr, "registry.corp:5000", "registry.corp_5000")

	if n := strings.Count(conf, "[[registry.mirror]]"); n != 2 {
		t.Errorf("registries.conf has %d mirrors, want 2:\n%s", n, conf)
	}
}

func TestPodmanAliasPullAll(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = aliasStore(t)
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{All: true, Stderr: io.Discard})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPull --all = %d, %v", code, err)
	}

	want := []string{"pull", "docker.io/library/x:v1", "registry.corp:5000/team/app:v1"}
	if got := fakeArgv(t, out); !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}

	for _, repo := range []string{"registry.corp:5000/team/app", "Registry.Corp:5000/team/app"} {
		code, err = PodmanPull(t.Context(), cfg, PodmanPullRun{
			Refs: []string{repo}, Args: []string{"--all-tags"}, Stderr: io.Discard,
		})
		if err != nil || code != 0 {
			t.Fatalf("PodmanPull --all-tags %s = %d, %v", repo, code, err)
		}

		if got, want := fakeArgv(t, out), []string{"pull", repo + ":v1"}; !slices.Equal(got, want) {
			t.Errorf("argv of --all-tags %s = %q, want %q", repo, got, want)
		}
	}
}

func TestPodmanAliasPullRef(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	ref := "registry.corp:5000/team/app:v1"

	code, err := PodmanPull(
		t.Context(),
		cfg,
		PodmanPullRun{Refs: []string{ref}, Stderr: io.Discard},
	)
	if err != nil || code != 0 {
		t.Fatalf("PodmanPull %s = %d, %v", ref, code, err)
	}

	if got, want := fakeArgv(t, out), []string{"pull", ref}; !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}

	conf := fakeRecord(t, out, "conf")
	wantRedirect(t, conf, confAddr(t, conf), "registry.corp:5000", "registry.corp_5000")
}

func TestPodmanAliasRefusesIpv6(t *testing.T) {
	tmp := isolateTempDir(t)
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	const ref = "[::1]:5000/x:y"

	_, pullErr := PodmanPull(t.Context(), cfg, PodmanPullRun{Refs: []string{ref}})
	_, pushErr := PodmanPush(t.Context(), cfg, PodmanPushRun{Image: ref})

	for _, err := range []error{pullErr, pushErr} {
		if err == nil || !strings.Contains(err.Error(), "an IPv6 registry host is not supported") ||
			!strings.Contains(err.Error(), ref) {
			t.Errorf("error = %v, want the IPv6 refusal naming %q", err, ref)
		}
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("podman ran %d times", n)
	}

	if _, err := os.Stat(out + ".info"); err == nil {
		t.Error("podman info ran before the refusal")
	}

	if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
		t.Errorf("directories of registries.conf: %v", dirs)
	}
}

// wantRedirect checks that conf sends host to the mirror addr/alias.
func wantRedirect(t *testing.T, conf, addr, host, alias string) {
	t.Helper()

	block := fmt.Sprintf(
		"\n[[registry]]\nprefix = %q\nlocation = %q\nblocked = true\n"+
			"\n[[registry.mirror]]\nlocation = %q\ninsecure = true\n",
		host, host, addr+"/"+alias,
	)
	if !strings.Contains(conf, block) {
		t.Errorf("registries.conf lacks the block%s\nin\n%s", block, conf)
	}
}

// aliasStore returns a flat store directory with the tag v1 of
// registry.corp_5000/team/app, the alias of registry.corp:5000/team/app, and
// of docker.io/library/x.
func aliasStore(t *testing.T) string {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"

	sess := startTestSession(t, cfg, SessionOption{})

	for _, repo := range []string{"registry.corp_5000/team/app", "docker.io/library/x"} {
		resp, body := pushImage(t, "http://"+sess.Addr(), repo, "v1")
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("PUT manifest %s: status %d, body %s", repo, resp.StatusCode, body)
		}
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return cfg.Store.Dir
}
