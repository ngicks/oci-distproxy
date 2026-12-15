package distproxy

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStagedStoreDir(t *testing.T) {
	cache := t.TempDir()

	got, err := StagedStoreDir("", func() (string, error) { return cache, nil })
	if want := filepath.Join(cache, "oci-distproxy", "store"); err != nil || got != want {
		t.Errorf("StagedStoreDir = %q, %v; want %q", got, err, want)
	}

	errCache := errors.New("no cache directory")
	if _, err := StagedStoreDir("", func() (string, error) { return "", errCache }); !errors.Is(
		err,
		errCache,
	) {
		t.Errorf("StagedStoreDir with a failing cache directory = %v, want %v", err, errCache)
	}
}

func TestStagedStoreDirDefaultsToUserCacheDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	got, err := StagedStoreDir("", nil)
	if want := filepath.Join(cache, "oci-distproxy", "store"); err != nil || got != want {
		t.Errorf("StagedStoreDir(\"\", nil) = %q, %v; want %q", got, err, want)
	}
}

func TestStagedStoreDirConfigured(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)

	failingCache := func() (string, error) { return "", errors.New("no cache directory") }

	for _, tc := range []struct {
		name, configured, want string
	}{
		{"absolute", filepath.Join(work, "abs"), filepath.Join(work, "abs")},
		{"relative", filepath.Join("rel", "staged"), filepath.Join(work, "rel", "staged")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StagedStoreDir(tc.configured, failingCache)
			if err != nil || got != tc.want {
				t.Errorf("StagedStoreDir(%q) = %q, %v; want %q", tc.configured, got, err, tc.want)
			}

			if _, err := os.Stat(tc.want); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("StagedStoreDir created %s: %v", tc.want, err)
			}
		})
	}
}

func TestWithStagedStore(t *testing.T) {
	cache := t.TempDir()
	staged := filepath.Join(cache, "oci-distproxy", "store")
	userCacheDir := func() (string, error) { return cache, nil }

	for _, tc := range []struct {
		name string
		in   StoreConfig
		want StoreConfig
	}{
		{"no location", StoreConfig{Layout: "registry"}, StoreConfig{Dir: staged, Layout: "registry"}},
		{"no layout", StoreConfig{}, StoreConfig{Dir: staged, Layout: "registry"}},
		{
			"dir", StoreConfig{Dir: "/srv/store", Layout: "flat"},
			StoreConfig{Dir: "/srv/store", Layout: "flat"},
		},
		{"tar", StoreConfig{Tar: "/x.tar", Layout: "flat"}, StoreConfig{Tar: "/x.tar", Layout: "flat"}},
		{
			"url", StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"},
			StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"},
		},
		{
			"s3", StoreConfig{S3: S3Config{Bucket: "b"}, Layout: "flat"},
			StoreConfig{S3: S3Config{Bucket: "b"}, Layout: "flat"},
		},
		{"ssh", StoreConfig{Ssh: "host", Layout: "flat"}, StoreConfig{Ssh: "host", Layout: "flat"}},
		{
			"other store option", StoreConfig{StageDir: "/stage", Layout: "registry"},
			StoreConfig{Dir: staged, StageDir: "/stage", Layout: "registry"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, isStaged, err := tc.in.withStagedStore("", userCacheDir)
			if err != nil {
				t.Fatal(err)
			}

			if isStaged != (tc.want.Dir == staged) {
				t.Errorf("withStagedStore reports staged = %t", isStaged)
			}

			if got.Dir != tc.want.Dir || got.Tar != tc.want.Tar || got.Url != tc.want.Url ||
				got.S3.Bucket != tc.want.S3.Bucket || got.StageDir != tc.want.StageDir ||
				got.Layout != tc.want.Layout {
				t.Errorf("withStagedStore = %+v, want %+v", got, tc.want)
			}
		})
	}

	_, _, err := StoreConfig{Layout: "flat"}.withStagedStore("", userCacheDir)
	if err == nil || !strings.Contains(err.Error(), staged) ||
		!strings.Contains(err.Error(), "--dir") {
		t.Errorf("withStagedStore with the layout flat = %v, want an error naming %s and --dir",
			err, staged)
	}

	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("withStagedStore created %s: %v", staged, err)
	}
}

func TestWithStagedStoreConfiguredDir(t *testing.T) {
	cache, configured := t.TempDir(), filepath.Join(t.TempDir(), "staged")
	userCacheDir := func() (string, error) { return cache, nil }

	got, isStaged, err := StoreConfig{}.withStagedStore(configured, userCacheDir)
	if err != nil || !isStaged || got.Dir != configured || got.Layout != "registry" {
		t.Errorf("withStagedStore(%q) = %+v, %t, %v; want the staged store %s",
			configured, got, isStaged, err, configured)
	}

	got, isStaged, err = StoreConfig{Dir: "/srv/store", Layout: "flat"}.withStagedStore(
		configured, userCacheDir,
	)
	if err != nil || isStaged || got.Dir != "/srv/store" {
		t.Errorf("withStagedStore of a store directory = %+v, %t, %v; want /srv/store",
			got, isStaged, err)
	}

	assertEmptyDir(t, cache)

	if _, err := os.Stat(configured); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("withStagedStore created %s: %v", configured, err)
	}
}

func TestPodmanPushStagedStoreConfiguredDir(t *testing.T) {
	isolateTempDir(t)
	bin, out := fakePodman(t)
	cache, staged := t.TempDir(), filepath.Join(t.TempDir(), "a", "staged")

	cfg := DefaultConfig()
	cfg.Podman.Bin = bin
	cfg.Staged.Dir = staged

	code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
		Image:        "docker.io/example/app:v1",
		UserCacheDir: func() (string, error) { return cache, nil },
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPush = %d, %v", code, err)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("podman ran %d times, want 1", n)
	}

	for _, dir := range []string{filepath.Dir(staged), staged} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v; want a directory of the mode 0700", dir, info, err)
		}
	}

	assertEmptyDir(t, cache)
}

func TestPodmanPushStagedStore(t *testing.T) {
	isolateTempDir(t)
	bin, out := fakePodman(t)
	cache := t.TempDir()

	cfg := DefaultConfig()
	cfg.Podman.Bin = bin

	code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
		Image:        "docker.io/example/app:v1",
		UserCacheDir: func() (string, error) { return cache, nil },
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPush = %d, %v", code, err)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("podman ran %d times, want 1", n)
	}

	assertStagedStoreMode(t, cache)
}

func TestPodmanPushRefusedLeavesNoStagedStore(t *testing.T) {
	for _, tc := range []struct {
		name string
		// setup returns the podman.bin of the run.
		setup func(t *testing.T) string
		want  string
	}{
		{"podman not found", func(t *testing.T) string {
			t.Setenv("PATH", t.TempDir())
			return ""
		}, "podman"},
		{"remote podman", func(t *testing.T) string {
			bin, _ := fakePodman(t)
			t.Setenv("FAKE_PODMAN_INFO", "true")

			return bin
		}, "runs as a remote client"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTempDir(t)
			cache := t.TempDir()

			cfg := DefaultConfig()
			cfg.Podman.Bin = tc.setup(t)

			code, err := PodmanPush(t.Context(), cfg, PodmanPushRun{
				Image:        "docker.io/example/app:v1",
				UserCacheDir: func() (string, error) { return cache, nil },
			})
			if err == nil || code != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("PodmanPush = %d, %v; want an error with %q", code, err, tc.want)
			}

			assertEmptyDir(t, cache)
		})
	}
}

func TestPodmanPullStagedStoreMissing(t *testing.T) {
	isolateTempDir(t)
	bin, out := fakePodman(t)
	cache := t.TempDir()

	cfg := DefaultConfig()
	cfg.Podman.Bin = bin

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
		Refs:         []string{"docker.io/example/app:v1"},
		UserCacheDir: func() (string, error) { return cache, nil },
	})

	staged := filepath.Join(cache, "oci-distproxy", "store")
	if err == nil || code != 0 || !strings.Contains(err.Error(), staged) {
		t.Errorf("PodmanPull = %d, %v; want an error naming %s", code, err, staged)
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("podman ran %d times", n)
	}

	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("PodmanPull created %s: %v", staged, err)
	}
}

func TestRunPodmanNeedsStore(t *testing.T) {
	isolateTempDir(t)
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Podman.Bin = bin

	code, err := RunPodman(t.Context(), cfg, PodmanRun{Args: []string{"images"}})
	if !errors.Is(err, errNoStore) || code != 0 {
		t.Errorf("RunPodman without a store = %d, %v; want %v", code, err, errNoStore)
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("podman ran %d times", n)
	}
}

// assertStagedStoreMode checks that the staged store below cache and the
// directory above it exist with the mode 0700.
func assertStagedStoreMode(t *testing.T, cache string) {
	t.Helper()

	for _, dir := range []string{
		filepath.Join(cache, "oci-distproxy"),
		filepath.Join(cache, "oci-distproxy", "store"),
	} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v; want a directory of the mode 0700", dir, info, err)
		}
	}
}
