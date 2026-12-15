package commands

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestStagedStoreLocation runs podman push, podman pull and store hold with
// the store location, staged.dir and OCI_DISTPROXY_STAGED_DIR in each
// combination and checks the store directory each command uses.
func TestStagedStoreLocation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	for _, tc := range []struct {
		name string
		// config returns the config file content. d names the candidate
		// directories.
		config func(d stagedDirs) string
		env    func(d stagedDirs) string
		flags  func(d stagedDirs) []string
		want   func(d stagedDirs) string
	}{
		{
			"staged.dir",
			func(d stagedDirs) string { return "staged:\n  dir: " + d.file + "\n" },
			func(stagedDirs) string { return "" },
			func(stagedDirs) []string { return nil },
			func(d stagedDirs) string { return d.file },
		},
		{
			"env over staged.dir",
			func(d stagedDirs) string { return "staged:\n  dir: " + d.file + "\n" },
			func(d stagedDirs) string { return d.env },
			func(stagedDirs) []string { return nil },
			func(d stagedDirs) string { return d.env },
		},
		{
			"user cache dir",
			func(stagedDirs) string { return "podman:\n  verify: false\n" },
			func(stagedDirs) string { return "" },
			func(stagedDirs) []string { return nil },
			func(d stagedDirs) string { return d.cache },
		},
		{
			"--dir over staged.dir",
			func(d stagedDirs) string { return "staged:\n  dir: " + d.file + "\n" },
			func(d stagedDirs) string { return d.env },
			func(d stagedDirs) []string { return []string{"--dir", d.flag} },
			func(d stagedDirs) string { return d.flag },
		},
		{
			"store.dir over staged.dir",
			func(d stagedDirs) string {
				return "staged:\n  dir: " + d.file + "\nstore:\n  dir: " + d.store + "\n"
			},
			func(d stagedDirs) string { return d.env },
			func(stagedDirs) []string { return nil },
			func(d stagedDirs) string { return d.store },
		},
	} {
		setup := func(t *testing.T) (d stagedDirs, config string, flags []string, want string) {
			t.Helper()

			d = newStagedDirs(t)
			config = filepath.Join(t.TempDir(), "config.yaml")

			if err := os.WriteFile(config, []byte(tc.config(d)), 0o644); err != nil {
				t.Fatal(err)
			}

			// The empty value counts as unset, which also keeps out a value
			// of the environment of the test.
			t.Setenv("OCI_DISTPROXY_STAGED_DIR", tc.env(d))

			return d, config, tc.flags(d), tc.want(d)
		}

		t.Run(tc.name+" podman push", func(t *testing.T) {
			d, config, flags, want := setup(t)
			bin, argv := recordingPodman(t, 0)

			err := executeWithConfig(t, config, slices.Concat(
				[]string{"podman", "push", "--podman-bin", bin}, flags,
				[]string{"docker.io/example/app:v1"},
			)...)
			if err != nil {
				t.Fatal(err)
			}

			if got := readArgv(t, argv); len(got) == 0 || got[0] != "push" {
				t.Errorf("argv = %q, want a push", got)
			}

			d.assertOnly(t, want)
		})

		t.Run(tc.name+" podman pull", func(t *testing.T) {
			d, config, flags, want := setup(t)
			bin, argv := recordingPodman(t, 0)

			err := executeWithConfig(t, config, slices.Concat(
				[]string{"podman", "pull", "--podman-bin", bin}, flags,
				[]string{"docker.io/example/app:v1"},
			)...)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("podman pull of a missing store = %v, want an error naming %s", err, want)
			}

			if _, err := os.Stat(argv); err == nil {
				t.Error("podman ran for a missing store")
			}

			d.assertOnly(t, "")
		})

		t.Run(tc.name+" store hold", func(t *testing.T) {
			d, config, flags, want := setup(t)

			holder := startCli(t, slices.Concat(
				[]string{"--config", config, "store", "hold"}, flags,
			)...)
			assertHoldLine(t, holder.line(t), want)
			holder.closeStdin(t)

			if code := holder.wait(t); code != 0 {
				t.Errorf("store hold exited with %d; stderr:\n%s", code, holder.stderrText())
			}

			d.assertOnly(t, want)
		})
	}
}

// stagedDirs are the candidate store directories of
// TestStagedStoreLocation. None of them exists before a run.
type stagedDirs struct {
	// cache is the staged store below the user cache directory.
	cache string
	// file is staged.dir of the config file.
	file string
	// env is OCI_DISTPROXY_STAGED_DIR.
	env string
	// flag is --dir.
	flag string
	// store is store.dir of the config file.
	store string
}

// newStagedDirs points XDG_CACHE_HOME at a new directory and returns the
// candidate directories.
func newStagedDirs(t *testing.T) stagedDirs {
	t.Helper()

	cache, root := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	return stagedDirs{
		cache: filepath.Join(cache, "oci-distproxy", "store"),
		file:  filepath.Join(root, "file"),
		env:   filepath.Join(root, "env"),
		flag:  filepath.Join(root, "flag"),
		store: filepath.Join(root, "store"),
	}
}

// assertOnly checks that want is a directory and that no other candidate
// exists. An empty want checks that no candidate exists.
func (d stagedDirs) assertOnly(t *testing.T, want string) {
	t.Helper()

	for _, dir := range []string{d.cache, d.file, d.env, d.flag, d.store} {
		info, err := os.Stat(dir)

		switch {
		case dir == want && (err != nil || !info.IsDir()):
			t.Errorf("store directory %s: %v, want a directory", dir, err)
		case dir != want && !errors.Is(err, os.ErrNotExist):
			t.Errorf("%s exists: %v, want nothing there", dir, err)
		}
	}
}

// executeWithConfig runs the command tree with args and the config file
// config.
func executeWithConfig(t *testing.T, config string, args ...string) error {
	t.Helper()

	root := rootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(append([]string{"--config", config}, args...))

	return root.ExecuteContext(t.Context())
}
