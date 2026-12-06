package commands

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestSkopeoCopyCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitCode int
		wantErr  error
	}{
		{"copied", 0, nil},
		{"ref failed", 3, &cli.ExitCodeError{Code: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, argv := recordingPodman(t, tc.exitCode)
			dest := filepath.Join(t.TempDir(), "dest")

			err := executePodman(t,
				"skopeo", "copy", "--src-remote", "--dest-dir", dest, "--dest-layout", "flat",
				"--skopeo-bin", bin, "registry.corp:5000/team/app:v1", "--", "--src-creds", "u:p",
			)

			if tc.wantErr == nil && err != nil {
				t.Fatalf("skopeo copy = %v, want nil", err)
			}

			if tc.wantErr != nil {
				e, ok := errors.AsType[*cli.ExitCodeError](err)
				if !ok || e.Code != 1 || e.Err != nil {
					t.Fatalf("skopeo copy = %#v, want exit code 1 and no error", err)
				}
			}

			got := readArgv(t, argv)
			want := []string{
				"copy", "--all", "--preserve-digests", "--dest-tls-verify=false",
				"--src-creds", "u:p", "docker://registry.corp:5000/team/app:v1",
			}

			if len(got) != len(want)+1 || !slices.Equal(got[:len(want)], want) ||
				!strings.HasSuffix(got[len(want)], "/registry.corp_5000/team/app:v1") {
				t.Errorf("argv = %q, want %q and the destination store", got, want)
			}
		})
	}
}

func TestSkopeoCopyUsageErrors(t *testing.T) {
	bin, argv := recordingPodman(t, 0)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--bogus", "docker.io/x/y:1"}, "unknown flag: --bogus"},
		{[]string{"--dir", "x", "docker.io/x/y:1"}, "unknown flag: --dir"},
		{nil, "no image ref"},
		{[]string{"ubuntu"}, `image ref "ubuntu" has no registry host`},
		{[]string{"--src-remote", "--dest-remote", "docker.io/x/y:1"}, "both set"},
		{[]string{"--all"}, `"flat" or "modified-oci"`},
	} {
		err := executePodman(t, append([]string{
			"skopeo",
			"copy",
			"--src-dir",
			t.TempDir(),
			"--dest-dir",
			filepath.Join(t.TempDir(), "d"),
			"--skopeo-bin",
			bin,
		}, tc.args...)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.SkopeoWrapperFailure || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("skopeo copy %q = %v, want exit code 125 and %q", tc.args, err, tc.want)
		}
	}

	if _, err := os.Stat(argv); err == nil {
		t.Error("skopeo ran for a refused copy")
	}
}
