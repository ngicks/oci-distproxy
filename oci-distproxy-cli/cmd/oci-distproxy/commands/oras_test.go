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
				"m.json",
				"--",
				"--media-type",
				"application/x",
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
				"manifest", "push", "--media-type", "application/x",
				"--plain-http", "--distribution-spec", "v1.1-referrers-api", "--",
			}

			if len(got) != len(head)+2 || !slices.Equal(got[:len(head)], head) ||
				!strings.HasSuffix(got[len(head)], "/registry.corp_5000/team/app:v1,v2") ||
				got[len(head)+1] != "m.json" {
				t.Errorf("argv = %q, want %q, the ref in the store and m.json", got, head)
			}
		})
	}
}

// TestOrasStoreDashFile passes files that start with - before -- and the
// options of oras after it.
func TestOrasStoreDashFile(t *testing.T) {
	bin, argv := recordingPodman(t, 0)
	store := filepath.Join(t.TempDir(), "store")

	for _, tc := range []struct {
		name    string
		tail    []string
		options []string
	}{
		{"with options", []string{"--", "-a", "k=v"}, []string{"-a", "k=v"}},
		{"without --", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := executePodman(t, slices.Concat([]string{
				"oras", "push", "--dir", store, "--oras-bin", bin,
				"docker.io/x/y:v1", "-notes.txt", "--help",
			}, tc.tail)...)
			if err != nil {
				t.Fatalf("oras push -notes.txt --help %q = %v, want nil", tc.tail, err)
			}

			got := readArgv(t, argv)
			head := slices.Concat([]string{"push"}, tc.options, []string{"--plain-http", "--"})

			if len(got) != len(head)+3 || !slices.Equal(got[:len(head)], head) ||
				!strings.HasSuffix(got[len(head)], "/docker.io/x/y:v1") ||
				!slices.Equal(got[len(head)+1:], []string{"-notes.txt", "--help"}) {
				t.Errorf("argv = %q, want %q, the ref in the store, -notes.txt and --help",
					got, head)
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
		{[]string{"discover"}, dir, "no image ref"},
		{[]string{"discover"}, append(dir, "--", "--format", "json"), "no image ref"},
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
				"cp", "--from-username", "u", "-r", "--to-plain-http", "--to-distribution-spec",
				"v1.1-referrers-api", "--", "registry.corp:5000/team/app:v1",
			}

			if len(got) != len(want)+1 || !slices.Equal(got[:len(want)], want) ||
				!strings.HasSuffix(got[len(want)], "/registry.corp_5000/team/app:v1") {
				t.Errorf("argv = %q, want %q and the destination store", got, want)
			}
		})
	}
}

// TestOrasCopyRefsFileStdin reads a ref from standard input after the ref
// of the arguments.
func TestOrasCopyRefsFileStdin(t *testing.T) {
	bin, argv := recordingPodman(t, 0)
	dest := filepath.Join(t.TempDir(), "dest")

	root := rootCmd()
	root.SetIn(strings.NewReader("# refs\n\ndocker.io/library/busybox:1.37.0\n"))

	if err := executeRoot(t, root,
		"oras", "cp", "--src-remote", "--dest-dir", dest, "--dest-layout", "flat",
		"--oras-bin", bin, "--refs-file", "-", "registry.corp:5000/team/app:v1",
	); err != nil {
		t.Fatalf("oras cp --refs-file - = %v, want nil", err)
	}

	// The fake oras keeps the arguments of its last run, the ref of stdin.
	got := readArgv(t, argv)
	if len(got) < 2 || got[len(got)-2] != "docker.io/library/busybox:1.37.0" ||
		!strings.HasSuffix(got[len(got)-1], "/docker.io/library/busybox:1.37.0") {
		t.Errorf("argv = %q, want the ref of stdin on both sides", got)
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
