package commands

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestOrasStoreCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitCode int
	}{
		{"oras succeeds", 0},
		{"oras fails", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, argv := recordingPodman(t, tc.exitCode)
			store := filepath.Join(t.TempDir(), "store")

			err := executePodman(
				t,
				"oras",
				"manifest",
				"push",
				"--dir",
				store,
				"--layout",
				"flat",
				"--oras-bin",
				bin,
				"registry.corp:5000/team/app:v1,v2",
				"--",
				"--media-type",
				"application/x",
				"m.json",
			)

			if tc.exitCode == 0 && err != nil {
				t.Fatalf("oras manifest push = %v, want nil", err)
			}

			if tc.exitCode != 0 {
				e, ok := errors.AsType[*cli.ExitCodeError](err)
				if !ok || e.Code != tc.exitCode || e.Err != nil {
					t.Fatalf("oras manifest push = %#v, want exit code %d and no error",
						err, tc.exitCode)
				}
			}

			got := readArgv(t, argv)
			head := []string{
				"manifest", "push", "--plain-http", "--distribution-spec", "v1.1-referrers-api",
			}
			tail := []string{"--media-type", "application/x", "m.json"}

			if len(got) != len(head)+1+len(tail) || !slices.Equal(got[:len(head)], head) ||
				!strings.HasSuffix(got[len(head)], "/registry.corp_5000/team/app:v1,v2") ||
				!slices.Equal(got[len(head)+1:], tail) {
				t.Errorf("argv = %q, want %q, the ref in the store and %q", got, head, tail)
			}
		})
	}
}

func TestOrasStoreUsageErrors(t *testing.T) {
	bin, argv := recordingPodman(t, 0)
	dir := []string{"--dir", filepath.Join(t.TempDir(), "s")}

	for _, tc := range []struct {
		command []string
		args    []string
		want    string
	}{
		{
			[]string{"discover"}, append(dir, "--format", "json", "docker.io/x/y:1"),
			"unknown flag: --format",
		},
		{
			[]string{"discover"}, append(dir, "docker.io/x/y:1", "--", "--plain-http"),
			"--plain-http is refused",
		},
		{[]string{"discover"}, dir, "no image ref"},
		{
			[]string{"attach"}, append(dir, "--read-only", "docker.io/x/y:1", "f"),
			"unknown flag: --read-only",
		},
		{
			[]string{"manifest", "push"},
			[]string{"--tar", "x.tar", "--layout", "flat", "docker.io/x/y:1", "m.json"},
			`tar store "x.tar" is read-only`,
		},
	} {
		err := executePodman(t, slices.Concat(
			[]string{"oras"}, tc.command, []string{"--oras-bin", bin}, tc.args,
		)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.SkopeoWrapperFailure || e.Err == nil ||
			!strings.Contains(e.Err.Error(), tc.want) {
			t.Errorf("oras %q %q = %v, want exit code 125 and an error containing %q",
				tc.command, tc.args, err, tc.want)
		}
	}

	if _, err := os.Stat(argv); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("oras ran: stat %s = %v", argv, err)
	}
}
