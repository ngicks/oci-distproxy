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

func TestOrasCopyCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitCode int
		wantCode int
	}{
		{"copied", 0, 0},
		{"ref failed", 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, argv := recordingPodman(t, tc.exitCode)
			dest := filepath.Join(t.TempDir(), "dest")

			err := executePodman(t,
				"oras", "cp", "--src-remote", "--dest-dir", dest, "--dest-layout", "flat",
				"--oras-bin", bin, "registry.corp:5000/team/app:v1", "--", "--from-username", "u",
			)

			if tc.wantCode == 0 && err != nil {
				t.Fatalf("oras cp = %v, want nil", err)
			}

			if tc.wantCode != 0 {
				e, ok := errors.AsType[*cli.ExitCodeError](err)
				if !ok || e.Code != tc.wantCode || e.Err != nil {
					t.Fatalf("oras cp = %#v, want exit code %d and no error", err, tc.wantCode)
				}
			}

			got := readArgv(t, argv)
			want := []string{
				"cp", "-r", "--to-plain-http", "--to-distribution-spec", "v1.1-referrers-api",
				"--from-username", "u", "registry.corp:5000/team/app:v1",
			}

			if len(got) != len(want)+1 || !slices.Equal(got[:len(want)], want) ||
				!strings.HasSuffix(got[len(want)], "/registry.corp_5000/team/app:v1") {
				t.Errorf("argv = %q, want %q and the destination store", got, want)
			}
		})
	}
}

func TestOrasCopyUsageErrors(t *testing.T) {
	bin, argv := recordingPodman(t, 0)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--dir", "x", "docker.io/x/y:v1"}, "unknown flag: --dir"},
		{[]string{"--all"}, "unknown flag: --all"},
		{nil, "no image ref"},
		{[]string{"docker.io/x/y"}, `image ref "docker.io/x/y" has no tag and no digest`},
		{[]string{"docker.io/x/y:v1", "--", "--to-plain-http"}, "--to-plain-http is refused"},
	} {
		err := executePodman(t, slices.Concat([]string{
			"oras", "cp", "--src-dir", t.TempDir(), "--dest-dir", filepath.Join(t.TempDir(), "d"),
			"--oras-bin", bin,
		}, tc.args)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.SkopeoWrapperFailure || e.Err == nil ||
			!strings.Contains(e.Err.Error(), tc.want) {
			t.Errorf("oras cp %q = %v, want exit code 125 and an error containing %q",
				tc.args, err, tc.want)
		}
	}

	if _, err := os.Stat(argv); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("oras ran: stat %s = %v", argv, err)
	}
}
