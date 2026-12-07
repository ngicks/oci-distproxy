package commands

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestPodmanPullVerifyFlags(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "trusted.gpg")
	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	const ref = "docker.io/library/busybox:latest"

	for _, tc := range []struct {
		name string
		env  string
		args []string
		// want is the refusal, or "" for a podman run.
		want string
	}{
		{"verify without key file", "", []string{"--verify"}, "--verify needs a file"},
		{"verify with key file", "", []string{"--verify", "--key-file", keyFile}, ""},
		{
			"verify with fingerprint", "",
			[]string{"--verify", "--key-file", keyFile, "--fingerprint", "ABCD"},
			"cannot pin fingerprints",
		},
		{"key file without verify", "", []string{"--key-file", keyFile}, ""},
		{"env turns verify on", "true", nil, "--verify needs a file"},
		{"flag turns verify off", "true", []string{"--verify=false"}, ""},
		{"env turns verify off", "false", nil, ""},
		{"flag over env false", "false", []string{"--verify"}, "--verify needs a file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("OCI_DISTPROXY_PODMAN_VERIFY", tc.env)
			}

			bin, argv := recordingPodman(t, 0)

			args := append(
				[]string{"podman", "pull", "--dir", t.TempDir(), "--podman-bin", bin},
				tc.args...,
			)

			err := executePodman(t, append(args, ref)...)

			if tc.want == "" {
				if err != nil {
					t.Fatalf("podman pull %q = %v, want a podman run", tc.args, err)
				}

				if _, err := os.Stat(argv); err != nil {
					t.Errorf("podman did not run: %v", err)
				}

				return
			}

			e, ok := errors.AsType[*cli.ExitCodeError](err)
			if !ok || e.Code != cli.PodmanWrapperFailure ||
				!strings.Contains(err.Error(), tc.want) {
				t.Errorf("podman pull %q = %v, want exit code 125 and %q", tc.args, err, tc.want)
			}

			if _, err := os.Stat(argv); err == nil {
				t.Error("podman ran for a refused pull")
			}
		})
	}
}

func TestPodmanVerifyFlagOnPullOnly(t *testing.T) {
	bin, _ := recordingPodman(t, 0)

	for _, args := range [][]string{
		{"podman", "push", "--dir", t.TempDir(), "--podman-bin", bin, "--verify", "docker.io/x/y:1"},
		{"podman", "--dir", t.TempDir(), "--podman-bin", bin, "--verify", "--", "version"},
	} {
		err := executePodman(t, args...)
		if err == nil || !strings.Contains(err.Error(), "unknown flag: --verify") {
			t.Errorf("%q = %v, want the unknown flag", args, err)
		}
	}
}
