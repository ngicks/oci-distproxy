package commands

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestPodmanUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"podman", "--dir", "x"}, "no podman command"},
		{[]string{"podman", "--dir", "x", "run", "y"}, "put the podman command after --"},
		{[]string{"podman", "run", "--", "y"}, "put the podman command after --"},
		{[]string{"podman", "--dir", "x", "--"}, "no podman command after --"},
		{[]string{"podman", "--bogus", "--", "version"}, "unknown flag: --bogus"},
	} {
		err := executePodman(t, tc.args...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.PodmanWrapperFailure || !strings.Contains(err.Error(), tc.want) {
			t.Errorf(
				"%q = %v, want exit code %d and %q",
				tc.args,
				err,
				cli.PodmanWrapperFailure,
				tc.want,
			)
		}
	}
}

func TestPodmanPassesThroughExitCode(t *testing.T) {
	bin, argv := recordingPodman(t, 3)

	args := []string{"pull", "--tls-verify=true", "--", "docker.io/library/busybox:1.37.0"}

	err := executePodman(t, append([]string{
		"podman", "--dir", t.TempDir(), "--podman-bin", bin, "--read-only", "--",
	}, args...)...)

	e, ok := errors.AsType[*cli.ExitCodeError](err)
	if !ok || e.Code != 3 || e.Err != nil {
		t.Fatalf("podman exiting 3 = %#v, want an ExitCodeError with code 3 and no error", err)
	}

	b, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Split(
		strings.TrimSuffix(string(b), "\x00"),
		"\x00",
	); !slices.Equal(
		got,
		args,
	) {
		t.Errorf("argv = %q, want %q", got, args)
	}
}

func TestPodmanRefusesRemote(t *testing.T) {
	for _, tc := range []struct {
		info string
		cmd  []string
		rest []string
	}{
		{"true", []string{"podman"}, []string{"--", "version"}},
		{"false", []string{"podman"}, []string{"--", "--remote", "version"}},
		{"true", []string{"podman", "pull"}, []string{"docker.io/library/busybox:1.37.0"}},
		{"true", []string{"podman", "push"}, []string{"docker.io/example/app:v1"}},
	} {
		bin, argv := recordingPodman(t, 0)
		t.Setenv("RECORDING_PODMAN_INFO", tc.info)

		err := executePodman(t, slices.Concat(
			tc.cmd, []string{"--dir", t.TempDir(), "--podman-bin", bin}, tc.rest,
		)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.PodmanWrapperFailure ||
			!strings.Contains(err.Error(), "remote client") {
			t.Errorf("%q %q with info %s = %v, want exit code 125 and the remote refusal",
				tc.cmd, tc.rest, tc.info, err)
		}

		if _, err := os.Stat(argv); err == nil {
			t.Errorf("%q %q with info %s: podman ran", tc.cmd, tc.rest, tc.info)
		}
	}
}

// TestPodmanDashBeforeSubcommand checks that the pull command gets its name
// only before --. After -- the name belongs to podman.
func TestPodmanDashBeforeSubcommand(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent-podman")

	err := executePodman(t,
		"podman", "--dir", t.TempDir(), "--podman-bin", absent, "--", "pull", "y",
	)
	if err == nil || !strings.Contains(err.Error(), absent) {
		t.Errorf("podman -- pull y = %v, want the pass-through looking for %s", err, absent)
	}

	err = executePodman(t, "podman", "pull", "--dir", t.TempDir(), "--podman-bin", absent, "y")
	if err == nil || !strings.Contains(err.Error(), `image ref "y" has no registry host`) {
		t.Errorf("podman pull y = %v, want the refusal of the pull command", err)
	}
}

func TestPodmanConfigShowsBin(t *testing.T) {
	t.Setenv("OCI_DISTPROXY_PODMAN_BIN", "/opt/podman")

	var stdout bytes.Buffer

	cmd := rootCmd()
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml"), "config"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(stdout.String(), `"podman": {`) ||
		!strings.Contains(stdout.String(), `"bin": "/opt/podman"`) {
		t.Errorf("config =\n%s\nwant the podman section", stdout.String())
	}
}

func executePodman(t *testing.T, args ...string) error {
	t.Helper()

	return executeRoot(t, rootCmd(), args...)
}

func executeRoot(t *testing.T, root *cobra.Command, args ...string) error {
	t.Helper()

	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(append([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml")}, args...))

	return root.ExecuteContext(t.Context())
}
