package commands

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestPodmanPullCommand(t *testing.T) {
	bin, argv := recordingPodman(t, 3)

	err := executePodman(t,
		"podman", "pull", "--dir", t.TempDir(), "--layout", "flat", "--podman-bin", bin,
		"docker.io/library/busybox:1.37.0", "ghcr.io/a/b:v1", "--", "--platform", "linux/arm64",
	)

	e, ok := errors.AsType[*cli.ExitCodeError](err)
	if !ok || e.Code != 3 || e.Err != nil {
		t.Fatalf("podman pull with podman exiting 3 = %#v, want exit code 3 and no error", err)
	}

	want := []string{
		"pull", "--platform", "linux/arm64", "docker.io/library/busybox:1.37.0", "ghcr.io/a/b:v1",
	}
	if got := readArgv(t, argv); !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}
}

func TestPodmanPullUsageErrors(t *testing.T) {
	bin, argv := recordingPodman(t, 0)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--bogus", "docker.io/x/y:1"}, "unknown flag: --bogus"},
		{[]string{"ubuntu"}, `image ref "ubuntu" has no registry host`},
		{nil, "no image ref"},
		{[]string{"--all", "docker.io/x/y:1"}, "--all takes no image ref"},
		{[]string{"--all", "--layout", "registry"}, `"flat" or "modified-oci"`},
	} {
		err := executePodman(t, append(
			[]string{"podman", "pull", "--dir", t.TempDir(), "--podman-bin", bin}, tc.args...,
		)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.PodmanWrapperFailure || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("podman pull %q = %v, want exit code 125 and %q", tc.args, err, tc.want)
		}
	}

	if _, err := os.Stat(argv); err == nil {
		t.Error("podman ran for a refused pull")
	}
}

// recordingPodman writes a podman that records its arguments in the file
// argv and exits with exitCode. It answers the podman info call of the
// remote check with $RECORDING_PODMAN_INFO, false by default, and records
// no arguments for it.
func recordingPodman(t *testing.T, exitCode int) (bin, argv string) {
	t.Helper()

	dir := t.TempDir()
	bin = filepath.Join(dir, "podman")
	argv = filepath.Join(dir, "argv")

	script := "#!/bin/sh\n" +
		"if [ \"$1\" = info ]; then echo \"${RECORDING_PODMAN_INFO:-false}\"; exit 0; fi\n" +
		"printf '%s\\0' \"$@\" > " + argv + "\nexit " + strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return bin, argv
}

func readArgv(t *testing.T, argv string) []string {
	t.Helper()

	b, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}
