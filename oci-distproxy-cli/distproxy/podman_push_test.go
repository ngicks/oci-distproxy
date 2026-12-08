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

func TestPodmanPushFake(t *testing.T) {
	const image = "docker.io/example/app:v1"

	const rs = "--remove-signatures"

	defaults := []string{"--compression-format", "zstd:chunked", "--compression-level", "20"}

	for _, tc := range []struct {
		name    string
		options []string
		want    []string
	}{
		{
			"no compression option", []string{"--quiet"},
			slices.Concat([]string{rs}, defaults, []string{"--quiet"}),
		},
		{
			"format", []string{"--compression-format", "gzip"},
			[]string{rs, "--compression-format", "gzip"},
		},
		{"level", []string{"--compression-level", "5"}, []string{rs, "--compression-level", "5"}},
		{
			"both", []string{"--compression-level", "3", "--compression-format", "zstd"},
			[]string{rs, "--compression-level", "3", "--compression-format", "zstd"},
		},
		{
			"format with =", []string{"--compression-format=gzip"},
			[]string{rs, "--compression-format=gzip"},
		},
		{
			"level with =", []string{"-q", "--compression-level=5"},
			[]string{rs, "-q", "--compression-level=5"},
		},
		{
			"remove-signatures given", []string{"--quiet", rs},
			slices.Concat(defaults, []string{"--quiet", rs}),
		},
		{
			"remove-signatures=false given", []string{rs + "=false", "--compression-format=gzip"},
			[]string{rs + "=false", "--compression-format=gzip"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := isolateTempDir(t)
			bin, out := fakePodman(t)

			cfg := DefaultConfig()
			cfg.Store.Dir = multiHostStore(t)
			cfg.Store.Layout = "flat"
			cfg.Podman.Bin = bin

			upload := whileFakeRuns(t, out, postUpload)

			code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
				Image: image, Args: tc.options, Stderr: io.Discard,
			})
			if err != nil || code != 0 {
				t.Fatalf("PodmanPush = %d, %v", code, err)
			}

			if got := <-upload; got != strconv.Itoa(http.StatusAccepted) {
				t.Errorf("POST upload while podman push runs: %s, want status 202", got)
			}

			conf := fakeRecord(t, out, "conf")
			addr := confAddr(t, conf)

			want := slices.Concat(
				[]string{"push"}, tc.want, []string{image, "docker://" + addr + "/" + image},
			)
			if got := fakeArgv(t, out); !slices.Equal(got, want) {
				t.Errorf("argv = %q, want %q", got, want)
			}

			wantConf, err := podmanconf.Registries(
				addr, []string{"docker.io", "ghcr.io", "localhost"},
			)
			if err != nil {
				t.Fatal(err)
			}

			if conf != wantConf {
				t.Errorf("registries.conf redirects other hosts than the store:\n%s", conf)
			}

			if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
				t.Errorf("directories of registries.conf after PodmanPush: %v", dirs)
			}
		})
	}
}

func TestPodmanPushDestination(t *testing.T) {
	bin, out := fakePodman(t)
	t.Setenv("FAKE_PODMAN_EXIT", "3")

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Podman.Bin = bin

	for image, dest := range map[string]string{
		"docker.io/app:v1":               "docker.io/library/app:v1",
		"ghcr.io/o/app":                  "ghcr.io/o/app",
		"registry.corp:5000/team/app:v1": "registry.corp_5000/team/app:v1",
		"Registry.Corp:5000/team/app:v2": "registry.corp_5000/team/app:v2",
		"localhost:5000/app":             "localhost_5000/app",
	} {
		code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{Image: image, Stderr: io.Discard})
		if err != nil || code != 3 {
			t.Fatalf("PodmanPush %s with podman exiting 3 = %d, %v; want 3, nil", image, code, err)
		}

		argv := fakeArgv(t, out)
		addr := confAddr(t, fakeRecord(t, out, "conf"))

		if got := argv[len(argv)-2:]; !slices.Equal(
			got,
			[]string{image, "docker://" + addr + "/" + dest},
		) {
			t.Errorf("source and destination of %s = %q, want the destination %s", image, got, dest)
		}
	}
}

func TestPodmanPushRefused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		image string
		store func(cfg *Config)
		want  string
	}{
		{"short name", "app:v1", nil, "no registry host"},
		{"ipv6", "[::1]:5000/app:v1", nil, "an IPv6 registry host is not supported"},
		{"digest", "docker.io/x/app@sha256:" + hex64, nil, "has a digest"},
		{"tag and digest", "docker.io/x/app:v1@sha256:" + hex64, nil, "has a digest"},
		{
			"read-only", "docker.io/x/app:v1",
			func(c *Config) { c.Serve.ReadOnly = true }, "serve.read_only",
		},
		{
			"tar", "docker.io/x/app:v1",
			func(c *Config) { c.Store.Dir, c.Store.Tar, c.Store.Layout = "", "/x.tar", "flat" },
			`tar store "/x.tar" is read-only: a push needs a store that takes writes`,
		},
		{
			"url", "docker.io/x/app:v1",
			func(c *Config) {
				c.Store.Dir, c.Store.Url, c.Store.Layout = "", "http://127.0.0.1:9/s", "flat"
			},
			"a url store without --url-write is read-only: set --url-write to push to it",
		},
		{
			"staged store with another layout", "docker.io/x/app:v1",
			func(c *Config) { c.Store.Dir, c.Store.Layout = "", "flat" },
			`has the layout "registry" and the configured layout is "flat"`,
		},
		{
			"staged store with url-write", "docker.io/x/app:v1",
			func(c *Config) { c.Store.Dir, c.Store.UrlWrite = "", true },
			"--url-write is set without --url",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := isolateTempDir(t)
			bin, out := fakePodman(t)

			cfg := DefaultConfig()
			cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
			cfg.Podman.Bin = bin

			if tc.store != nil {
				tc.store(&cfg)
			}

			code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{Image: tc.image})
			if err == nil || code != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("PodmanPush = %d, %v; want an error with %q", code, err, tc.want)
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
