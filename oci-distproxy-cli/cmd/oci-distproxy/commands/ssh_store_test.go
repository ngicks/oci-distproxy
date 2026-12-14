//go:build linux || darwin

package commands

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/fakessh"
)

// init runs the test binary as the fake ssh, or as oci-distproxy on the far
// node, when it starts through a symlink of that name. It runs before
// TestMain, and the far node gets the whole command tree.
func init() {
	switch filepath.Base(os.Args[0]) {
	case fakessh.Name:
		os.Exit(fakessh.Main(os.Args[1:]))
	case farBinName:
		os.Exit(runCli())
	}
}

// farBinName is the name of oci-distproxy on the far node of the tests.
const farBinName = "oci-distproxy"

// fakeSsh holds the links of the fake ssh and of the far oci-distproxy.
type fakeSsh struct {
	bin string
	// farDir holds farBin. Its name holds a space and a single quote, so
	// that the far command line must quote it.
	farDir string
	farBin string
	// pids is the file that gets the process id of each ssh command.
	pids string
}

// newFakeSsh links the fake ssh and the far oci-distproxy to the test
// binary. The far oci-distproxy reads no config file of the user, and every
// ssh command runs with the umask 027.
func newFakeSsh(t *testing.T) fakeSsh {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	f := fakeSsh{farDir: filepath.Join(t.TempDir(), "far bin's")}
	f.bin = filepath.Join(t.TempDir(), fakessh.Name)
	f.farBin = filepath.Join(f.farDir, farBinName)
	f.pids = filepath.Join(t.TempDir(), "pids")

	if err := os.Mkdir(f.farDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, link := range []string{f.bin, f.farBin} {
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv(distproxy.EnvConfigPath, filepath.Join(t.TempDir(), "absent.yaml"))
	t.Setenv(fakessh.EnvPids, f.pids)
	t.Setenv(fakessh.EnvUmask, "027")

	return f
}

// assertGone fails unless want ssh commands ran and none of them exists any
// more.
func (f fakeSsh) assertGone(t *testing.T, want int) {
	t.Helper()

	b, err := os.ReadFile(f.pids)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	lines := strings.Fields(string(b))
	if len(lines) != want {
		t.Errorf("ssh ran %d times, want %d", len(lines), want)
	}

	for _, line := range lines {
		pid, err := strconv.Atoi(line)
		if err != nil {
			t.Fatal(err)
		}

		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("signal 0 to ssh %d = %v, want %v", pid, err, syscall.ESRCH)
		}
	}
}

// TestPodmanPushPullOverSsh pushes an image of the real podman into the
// store of the far node and pulls it back. push names the programs with
// flags. pull names ssh through the environment, and finds the far
// oci-distproxy by its default name in the PATH of the far node, which
// inherits the PATH of the test.
func TestPodmanPushPullOverSsh(t *testing.T) {
	requirePodman(t)

	f := newFakeSsh(t)
	far := filepath.Join(t.TempDir(), "far")
	ref := testImageRef("ssh")

	importPodmanImage(t, ref, "ssh image")

	if err := executePodman(t,
		"podman", "push", "--ssh", "fake-host:"+far, "--ssh-bin", f.bin, "--remote-bin", f.farBin,
		ref, "--", "--quiet",
	); err != nil {
		t.Fatalf("podman push --ssh: %v", err)
	}

	podman(t, "rmi", ref)

	t.Setenv("OCI_DISTPROXY_SSH_BIN", f.bin)
	t.Setenv("PATH", f.farDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := executePodman(t,
		"podman", "pull", "--ssh", "fake-host:"+far, ref, "--", "--quiet",
	); err != nil {
		t.Fatalf("podman pull --ssh: %v", err)
	}

	if !podmanImageExists(t, ref) {
		t.Errorf("podman pull --ssh of the pushed %s left no image", ref)
	}

	f.assertGone(t, 4)

	// Every file the push wrote went through the SFTP server of the fake
	// ssh, whose umask is 027.
	var files int

	err := filepath.WalkDir(
		filepath.Join(far, "docker"),
		func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			info, err := d.Info()
			if err != nil {
				return err
			}

			if want := fs.FileMode(0o640); !d.IsDir() && info.Mode() != want {
				t.Errorf("mode of %s = %v, want %v", path, info.Mode(), want)
			}

			if want := fs.ModeDir | 0o750; d.IsDir() && info.Mode() != want {
				t.Errorf("mode of %s = %v, want %v", path, info.Mode(), want)
			}

			files++

			return nil
		},
	)
	if err != nil || files == 0 {
		t.Errorf("far store holds %d entries below docker, %v; want the pushed image", files, err)
	}
}

// TestPodmanPushPullOverSshStagedStore pushes into the staged store of the
// far node and pulls from it, with --ssh naming the host only. The far node
// shares the user cache directory of the test, so the image lands in the
// staged store of this directory. The four ssh commands prove that the
// image travelled through ssh.
func TestPodmanPushPullOverSshStagedStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	requirePodman(t)

	f := newFakeSsh(t)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	ref := testImageRef("ssh-staged")
	importPodmanImage(t, ref, "ssh staged image")

	sshFlags := []string{"--ssh", "fake-host", "--ssh-bin", f.bin, "--remote-bin", f.farBin}

	if err := executePodman(t, slices.Concat(
		[]string{"podman", "push"}, sshFlags, []string{ref, "--", "--quiet"},
	)...); err != nil {
		t.Fatalf("podman push --ssh fake-host: %v", err)
	}

	podman(t, "rmi", ref)

	if err := executePodman(t, slices.Concat(
		[]string{"podman", "pull"}, sshFlags, []string{ref, "--", "--quiet"},
	)...); err != nil {
		t.Fatalf("podman pull --ssh fake-host: %v", err)
	}

	if !podmanImageExists(t, ref) {
		t.Errorf("podman pull --ssh fake-host of the pushed %s left no image", ref)
	}

	if _, err := os.Stat(filepath.Join(cache, "oci-distproxy", "store", "docker")); err != nil {
		t.Errorf("staged store of the far node holds no registry layout: %v", err)
	}

	f.assertGone(t, 4)
}

func TestSshStoreFailuresExitWith125(t *testing.T) {
	podmanBin, argv := recordingPodman(t, 0)

	for _, tc := range []struct {
		name string
		env  []string
		args func(f fakeSsh) []string
		want string
	}{
		{
			name: "missing far binary",
			args: func(f fakeSsh) []string {
				return []string{"--remote-bin", filepath.Join(f.farDir, "absent")}
			},
			want: "has no executable oci-distproxy",
		},
		{
			name: "missing SFTP subsystem",
			env:  []string{fakessh.EnvNoSftp, "1"},
			args: func(f fakeSsh) []string { return []string{"--remote-bin", f.farBin} },
			want: "SFTP subsystem",
		},
		{
			name: "missing ssh",
			args: func(f fakeSsh) []string {
				return []string{"--ssh-bin", filepath.Join(f.farDir, "absent-ssh")}
			},
			want: "set --ssh-bin or ssh.bin",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSsh(t)

			for i := 0; i < len(tc.env); i += 2 {
				t.Setenv(tc.env[i], tc.env[i+1])
			}

			args := append([]string{
				"podman", "push", "--podman-bin", podmanBin, "--ssh", "fake-host:" + t.TempDir(),
				"--ssh-bin", f.bin,
			}, tc.args(f)...)

			err := executePodman(t, append(args, "docker.io/example/app:v1")...)

			var stderr bytes.Buffer
			if code := cli.Exit(&stderr, err); code != cli.PodmanWrapperFailure ||
				!strings.Contains(stderr.String(), tc.want) {
				t.Errorf("podman push = %d, %q; want %d and %q",
					code, stderr.String(), cli.PodmanWrapperFailure, tc.want)
			}

			if _, err := os.Stat(argv); err == nil {
				t.Error("podman ran without a store")
			}
		})
	}
}

func TestSshFlagsReachTheConfig(t *testing.T) {
	var stdout bytes.Buffer

	cmd := rootCmd()
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml"), "config"})

	t.Setenv("OCI_DISTPROXY_STORE_SSH", "env-host:/srv/store")
	t.Setenv("OCI_DISTPROXY_SSH_BIN", "/env/ssh")
	t.Setenv("OCI_DISTPROXY_SCP_REMOTE_BIN", "/env/oci-distproxy")

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`"ssh": "env-host:/srv/store"`, `"bin": "/env/ssh"`, `"remote_bin": "/env/oci-distproxy"`,
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("config =\n%s\nwant %s", stdout.String(), want)
		}
	}

	for _, sub := range [][]string{
		{"serve"}, {"podman"}, {"podman", "push"}, {"podman", "pull"}, {"skopeo", "copy"},
		{"oras", "cp"}, {"oras", "discover"}, {"gpg", "sign"}, {"gpg", "verify"},
	} {
		cmd := rootCmd()

		var help bytes.Buffer
		cmd.SetOut(&help)
		cmd.SetArgs(append(sub, "--help"))

		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%q --help: %v", sub, err)
		}

		for _, flag := range []string{"--ssh-bin", "--remote-bin"} {
			if !strings.Contains(help.String(), flag) {
				t.Errorf("%q --help does not list %s", sub, flag)
			}
		}
	}
}

// TestSshFlagsReachTheStore gives --ssh-bin and --remote-bin as flags to
// every command that opens a store, and expects the error about each named
// executable.
func TestSshFlagsReachTheStore(t *testing.T) {
	tool := writeScript(t, filepath.Join(t.TempDir(), "tool"), "exit 0\n")
	keys := filepath.Join(t.TempDir(), "keys.asc")

	if err := os.WriteFile(keys, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		// args returns the command line with the store loc and the ssh flags
		// before the operands.
		args func(loc, dest string, ssh []string) []string
	}{
		{"serve", func(loc, _ string, ssh []string) []string {
			return slices.Concat([]string{"serve", "--ssh", loc}, ssh)
		}},
		{"skopeo copy", func(loc, dest string, ssh []string) []string {
			return slices.Concat(
				[]string{"skopeo", "copy", "--skopeo-bin", tool, "--src-ssh", loc, "--dest-dir", dest},
				ssh, []string{"docker.io/x/y:v1"},
			)
		}},
		{"oras cp", func(loc, dest string, ssh []string) []string {
			return slices.Concat(
				[]string{"oras", "cp", "--oras-bin", tool, "--src-ssh", loc, "--dest-dir", dest},
				ssh, []string{"docker.io/x/y:v1"},
			)
		}},
		{"oras manifest fetch", func(loc, _ string, ssh []string) []string {
			return slices.Concat(
				[]string{"oras", "manifest", "fetch", "--oras-bin", tool, "--ssh", loc},
				ssh, []string{"docker.io/x/y:v1"},
			)
		}},
		{"gpg sign", func(loc, _ string, ssh []string) []string {
			return slices.Concat(
				[]string{
					"gpg", "sign", "--skopeo-bin", tool,
					"--key", "0123456789ABCDEF0123456789ABCDEF01234567", "--ssh", loc,
				},
				ssh, []string{"docker.io/x/y:v1"},
			)
		}},
		{"gpg verify", func(loc, _ string, ssh []string) []string {
			return slices.Concat(
				[]string{"gpg", "verify", "--skopeo-bin", tool, "--key-file", keys, "--ssh", loc},
				ssh, []string{"docker.io/x/y:v1"},
			)
		}},
	} {
		t.Run(tc.name+" --ssh-bin", func(t *testing.T) {
			sshBin := filepath.Join(t.TempDir(), "absent-ssh")

			args := tc.args("fake-host:"+t.TempDir(), t.TempDir(), []string{"--ssh-bin", sshBin})

			code, stderr := executeScp(t, args...)
			if code == 0 || !strings.Contains(stderr, `ssh executable "`+sshBin+`"`) {
				t.Errorf("%q = %d, %q; want the error about %s", args, code, stderr, sshBin)
			}
		})

		t.Run(tc.name+" --remote-bin", func(t *testing.T) {
			f := newFakeSsh(t)
			farBin := filepath.Join(t.TempDir(), "absent-oci-distproxy")

			args := tc.args("fake-host:"+t.TempDir(), t.TempDir(),
				[]string{"--ssh-bin", f.bin, "--remote-bin", farBin})

			code, stderr := executeScp(t, args...)
			if code == 0 ||
				!strings.Contains(stderr, `has no executable oci-distproxy "`+farBin+`"`) {
				t.Errorf("%q = %d, %q; want the error about %s", args, code, stderr, farBin)
			}
		})
	}
}
