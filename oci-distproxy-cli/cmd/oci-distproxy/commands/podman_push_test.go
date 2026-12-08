package commands

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestPodmanPushCommand(t *testing.T) {
	bin, argv := recordingPodman(t, 3)

	err := executePodman(t,
		"podman", "push", "--dir", t.TempDir(), "--podman-bin", bin,
		"docker.io/example/app:v1", "--", "--compression-level", "5",
	)

	e, ok := errors.AsType[*cli.ExitCodeError](err)
	if !ok || e.Code != 3 || e.Err != nil {
		t.Fatalf("podman push with podman exiting 3 = %#v, want exit code 3 and no error", err)
	}

	got := readArgv(t, argv)
	if len(got) != 6 ||
		!slices.Equal(
			got[:5],
			[]string{
				"push",
				"--remove-signatures",
				"--compression-level",
				"5",
				"docker.io/example/app:v1",
			},
		) ||
		!strings.HasSuffix(got[5], "/docker.io/example/app:v1") {
		t.Errorf(
			"argv = %q, want push, --remove-signatures, the option, the image and the store destination",
			got,
		)
	}
}

func TestPodmanPushUsageErrors(t *testing.T) {
	bin, argv := recordingPodman(t, 0)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--read-only", "docker.io/x/y:1"}, "unknown flag: --read-only"},
		{[]string{"--all", "docker.io/x/y:1"}, "unknown flag: --all"},
		{nil, "no image"},
		{[]string{"docker.io/x/y:1", "docker.io/x/z:1"}, "the destination is always the store"},
		{[]string{"ubuntu"}, `image ref "ubuntu" has no registry host`},
	} {
		err := executePodman(t, append(
			[]string{"podman", "push", "--dir", t.TempDir(), "--podman-bin", bin}, tc.args...,
		)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.PodmanWrapperFailure || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("podman push %q = %v, want exit code 125 and %q", tc.args, err, tc.want)
		}
	}

	if _, err := os.Stat(argv); err == nil {
		t.Error("podman ran for a refused push")
	}
}

func TestPodmanPushCommandStagedStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	bin, argv := recordingPodman(t, 0)

	if err := executePodman(t,
		"podman", "push", "--podman-bin", bin, "docker.io/example/app:v1",
	); err != nil {
		t.Fatal(err)
	}

	if got := readArgv(t, argv); len(got) == 0 || got[0] != "push" {
		t.Errorf("argv = %q, want a push", got)
	}

	staged := filepath.Join(cache, "oci-distproxy", "store")
	if info, err := os.Stat(staged); err != nil || !info.IsDir() {
		t.Errorf("staged store %s: %v, want a directory", staged, err)
	}
}

func TestPodmanPushCommandWithoutPodmanCreatesNoStagedStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("PATH", t.TempDir())

	err := executePodman(t, "podman", "push", "docker.io/example/app:v1")

	e, ok := errors.AsType[*cli.ExitCodeError](err)
	if !ok || e.Code != cli.PodmanWrapperFailure {
		t.Errorf("podman push without podman = %v, want a failure of the wrapper", err)
	}

	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
		t.Errorf("user cache directory holds %v, %v; want nothing", entries, err)
	}
}
