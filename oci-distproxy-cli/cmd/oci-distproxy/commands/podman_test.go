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
		{[]string{"podman", "--dir", "x", "pull", "y"}, "put the podman command after --"},
		{[]string{"podman", "pull", "--", "y"}, "put the podman command after --"},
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
	dir := t.TempDir()
	bin := filepath.Join(dir, "podman")
	argv := filepath.Join(dir, "argv")

	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > " + argv + "\nexit 3\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	args := []string{"pull", "--tls-verify=true", "--", "docker.io/library/busybox:latest"}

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

// TestPodmanDashBeforeSubcommand checks that a child command of podman gets
// its name only before --. After -- the name belongs to podman.
func TestPodmanDashBeforeSubcommand(t *testing.T) {
	var childArgs []string

	absent := filepath.Join(t.TempDir(), "absent-podman")

	err := executeRoot(t, rootWithChild(t, &childArgs),
		"podman", "--dir", t.TempDir(), "--podman-bin", absent, "--", "pull", "y",
	)
	if err == nil || !strings.Contains(err.Error(), absent) {
		t.Errorf("podman -- pull y = %v, want the pass-through looking for %s", err, absent)
	}

	if childArgs != nil {
		t.Errorf("the child pull ran with %q for podman -- pull y", childArgs)
	}

	if err := executeRoot(t, rootWithChild(t, &childArgs), "podman", "pull", "y"); err != nil {
		t.Fatalf("podman pull y: %v", err)
	}

	if !slices.Equal(childArgs, []string{"y"}) {
		t.Errorf("the child pull got %q, want [y]", childArgs)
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

func rootWithChild(t *testing.T, childArgs *[]string) *cobra.Command {
	t.Helper()

	root := rootCmd()

	podman, _, err := root.Find([]string{"podman"})
	if err != nil {
		t.Fatal(err)
	}

	podman.AddCommand(&cobra.Command{
		Use: "pull",
		RunE: func(_ *cobra.Command, args []string) error {
			*childArgs = args

			return nil
		},
	})

	return root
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
