//go:build linux || darwin

package commands

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/fakessh"
)

// TestScpMovesImagesBetweenTwoNodes runs scp pull and scp push between two
// private podman pools. The far node of the fake ssh has its own pool and
// its own user cache directory, which holds its staged store.
func TestScpMovesImagesBetweenTwoNodes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	requirePodman(t)

	localPool := os.Getenv("CONTAINERS_STORAGE_CONF")

	isolatePodmanStorage(t)

	farPool := os.Getenv("CONTAINERS_STORAGE_CONF")

	f := newFakeSsh(t)
	localCache, farCache := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", localCache)
	t.Setenv(fakessh.EnvFar, "CONTAINERS_STORAGE_CONF="+farPool+"\nXDG_CACHE_HOME="+farCache)

	sshFlags := []string{"--ssh-bin", f.bin, "--remote-bin", f.farBin}
	pulled, pushed := testImageRef("scp-pull"), testImageRef("scp-push")

	t.Setenv("CONTAINERS_STORAGE_CONF", farPool)
	importPodmanImage(t, pulled, "scp pull image")
	t.Setenv("CONTAINERS_STORAGE_CONF", localPool)
	importPodmanImage(t, pushed, "scp push image")

	code, stderr := executeScp(t, slices.Concat(
		[]string{"scp", "pull"}, sshFlags, []string{"fake-host", pulled, "--", "--quiet"},
	)...)
	if code != 0 {
		t.Fatalf("scp pull = %d; stderr:\n%s", code, stderr)
	}

	if !podmanImageExists(t, pulled) {
		t.Errorf("scp pull left no %s in the local pool", pulled)
	}

	// The private pools use the vfs driver.
	if n := strings.Count(stderr, "pulls whole layers"); n != 1 {
		t.Errorf("stderr of scp pull holds %d notes about whole layers, want 1:\n%s", n, stderr)
	}

	code, stderr = executeScp(t, slices.Concat(
		[]string{"scp", "push"}, sshFlags, []string{"fake-host", pushed, "--", "--quiet"},
	)...)
	if code != 0 {
		t.Fatalf("scp push = %d; stderr:\n%s", code, stderr)
	}

	t.Setenv("CONTAINERS_STORAGE_CONF", farPool)

	if !podmanImageExists(t, pushed) {
		t.Errorf("scp push left no %s in the far pool", pushed)
	}

	if _, err := os.Stat(filepath.Join(farCache, "oci-distproxy", "store", "docker")); err != nil {
		t.Errorf("staged store of the far node holds no registry layout: %v", err)
	}

	if _, err := os.Stat(filepath.Join(localCache, "oci-distproxy")); !errors.Is(
		err, os.ErrNotExist,
	) {
		t.Errorf("scp touched the user cache directory of this node: %v", err)
	}

	// pull: far push, store hold, SFTP. push: store hold, SFTP, far pull.
	f.assertGone(t, 6)
}

// TestScpRefReachesFarNodeUnchanged gives scp pull a ref full of shell
// syntax. The far oci-distproxy records its arguments and fails, so no
// local pull follows.
func TestScpRefReachesFarNodeUnchanged(t *testing.T) {
	f := newFakeSsh(t)
	dir := t.TempDir()
	argv, pwned := filepath.Join(dir, "argv"), filepath.Join(dir, "pwned")
	far := writeScript(t, filepath.Join(f.farDir, "recorder"),
		"printf '%s\\0' \"$@\" > "+shellWord(argv)+"\nexit 7\n")
	local, localArgv := scpPodman(t, "vfs", 0)

	ref := "docker.io/x/y:v1;touch " + pwned + " $(touch " + pwned + `) "q" 's' ` + "`x`\n|&<>*"

	code, stderr := executeScp(t,
		"scp", "pull", "--ssh-bin", f.bin, "--remote-bin", far, "--podman-bin", local,
		"fake-host", ref,
	)
	if code != 7 {
		t.Errorf("scp pull = %d, want the exit status 7 of the far node; stderr:\n%s", code, stderr)
	}

	if got, want := readArgv(
		t,
		argv,
	), []string{
		"scp",
		"far",
		"push",
		ref,
	}; !slices.Equal(
		got,
		want,
	) {
		t.Errorf("far arguments = %q, want %q", got, want)
	}

	if _, err := os.Stat(pwned); err == nil {
		t.Error("the far shell ran a command of the ref")
	}

	if _, err := os.Stat(localArgv); err == nil {
		t.Error("the local podman ran after the far node failed")
	}

	f.assertGone(t, 1)
}

// TestScpPassesPodmanExitStatus fails the podman of one node and expects its
// exit status from scp. The far oci-distproxy is the real one with a fake
// podman.
func TestScpPassesPodmanExitStatus(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip(
			"XDG_CACHE_HOME names the user cache directory of the far node on Linux only",
		)
	}

	for _, tc := range []struct {
		name      string
		verb      string
		localCode int
		farCode   int
		want      int
		// ran tells which podman must have run a pull or push.
		localRan, farRan bool
	}{
		{"far push of pull", "pull", 0, 3, 3, false, true},
		{"local pull of pull", "pull", 9, 0, 9, true, true},
		{"local push of push", "push", 9, 0, 9, true, false},
		{"far pull of push", "push", 0, 3, 3, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSsh(t)
			local, localArgv := scpPodman(t, "vfs", tc.localCode)
			far, farArgv := scpPodman(t, "vfs", tc.farCode)
			t.Setenv(fakessh.EnvFar, "OCI_DISTPROXY_PODMAN_BIN="+far+
				"\nXDG_CACHE_HOME="+t.TempDir())

			code, stderr := executeScp(t,
				"scp", tc.verb, "--ssh-bin", f.bin, "--remote-bin", f.farBin,
				"--podman-bin", local, "fake-host", "docker.io/example/app:v1",
			)
			if code != tc.want {
				t.Errorf("scp %s = %d, want %d; stderr:\n%s", tc.verb, code, tc.want, stderr)
			}

			for _, p := range []struct {
				name string
				argv string
				want bool
			}{{"local", localArgv, tc.localRan}, {"far", farArgv, tc.farRan}} {
				if _, err := os.Stat(p.argv); (err == nil) != p.want {
					t.Errorf("%s podman ran: %v, want %v", p.name, err == nil, p.want)
				}
			}
		})
	}
}

func TestScpWrapperFailuresExitWith125(t *testing.T) {
	failingSsh := writeScript(t, filepath.Join(t.TempDir(), "ssh"),
		"echo 'ssh: connect to host fake-host port 22: Connection refused' >&2\nexit 255\n")

	for _, tc := range []struct {
		name string
		args func(f fakeSsh) []string
		want string
	}{
		{
			name: "missing far binary",
			args: func(f fakeSsh) []string {
				return []string{
					"--ssh-bin", f.bin, "--remote-bin", filepath.Join(f.farDir, "absent"),
					"fake-host", "docker.io/example/app:v1",
				}
			},
			want: "has no executable oci-distproxy",
		},
		{
			name: "failed ssh",
			args: func(f fakeSsh) []string {
				return []string{
					"--ssh-bin", failingSsh, "--remote-bin", f.farBin,
					"fake-host", "docker.io/example/app:v1",
				}
			},
			want: "ssh failed with exit status 255",
		},
		{
			name: "missing ssh",
			args: func(f fakeSsh) []string {
				return []string{
					"--ssh-bin", filepath.Join(f.farDir, "absent-ssh"),
					"fake-host", "docker.io/example/app:v1",
				}
			},
			want: "set --ssh-bin or ssh.bin",
		},
		{
			name: "ref without tag and digest",
			args: func(f fakeSsh) []string {
				return []string{"--ssh-bin", f.bin, "fake-host", "docker.io/example/app"}
			},
			want: `image ref "docker.io/example/app" has no tag and no digest`,
		},
		{
			name: "host with a directory",
			args: func(f fakeSsh) []string {
				return []string{
					"--ssh-bin", f.bin, "fake-host:/srv/store", "docker.io/example/app:v1",
				}
			},
			want: "holds a colon",
		},
		{
			name: "no ref",
			args: func(f fakeSsh) []string { return []string{"--ssh-bin", f.bin, "fake-host"} },
			want: "at least one image ref",
		},
	} {
		for _, verb := range []string{"pull", "push"} {
			t.Run(tc.name+" "+verb, func(t *testing.T) {
				f := newFakeSsh(t)
				local, localArgv := scpPodman(t, "vfs", 0)
				t.Setenv(fakessh.EnvFar, "XDG_CACHE_HOME="+t.TempDir())

				code, stderr := executeScp(t, slices.Concat(
					[]string{"scp", verb, "--podman-bin", local}, tc.args(f),
				)...)
				if code != cli.PodmanWrapperFailure || !strings.Contains(stderr, tc.want) {
					t.Errorf("scp %s = %d, %q; want %d and %q",
						verb, code, stderr, cli.PodmanWrapperFailure, tc.want)
				}

				if _, err := os.Stat(localArgv); err == nil {
					t.Error("the local podman ran")
				}
			})
		}
	}
}

// TestScpInterruptDuringFarCommand interrupts scp pull while the far
// command runs. The far command sees the EOF of its stdin, and no local pull
// follows.
func TestScpInterruptDuringFarCommand(t *testing.T) {
	f := newFakeSsh(t)
	dir := t.TempDir()
	ready, eof := filepath.Join(dir, "ready"), filepath.Join(dir, "eof")
	far := writeScript(t, filepath.Join(f.farDir, "reader"),
		": > "+shellWord(ready)+"\ncat > /dev/null\n: > "+shellWord(eof)+"\n")
	local, localArgv := scpPodman(t, "vfs", 0)

	p := startCli(t,
		"scp", "pull", "--ssh-bin", f.bin, "--remote-bin", far, "--podman-bin", local,
		"fake-host", "docker.io/example/app:v1",
	)

	deadline := time.Now().Add(cliProcTimeout)

	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("the far command did not start")
		}

		time.Sleep(10 * time.Millisecond)
	}

	if err := p.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}

	if code := p.wait(t); code != cli.PodmanWrapperFailure {
		t.Errorf("interrupted scp pull exited with %d, want %d; stderr:\n%s",
			code, cli.PodmanWrapperFailure, p.stderrText())
	}

	if !strings.Contains(p.stderrText(), "signal") {
		t.Errorf("stderr of the interrupted scp pull = %q, want the signal", p.stderrText())
	}

	if _, err := os.Stat(localArgv); err == nil {
		t.Error("the local podman ran after the interrupt")
	}

	if _, err := os.Stat(eof); err != nil {
		t.Errorf("the far command saw no EOF of its stdin: %v", err)
	}

	f.assertGone(t, 1)
}

// TestScpPullNotesWholeLayers expects the note about whole layers from a
// node whose podman uses a driver other than overlay, and none from an
// overlay node.
func TestScpPullNotesWholeLayers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip(
			"XDG_CACHE_HOME names the user cache directory of the far node on Linux only",
		)
	}

	for _, tc := range []struct {
		driver string
		want   int
	}{
		{"vfs", 1},
		{"overlay", 0},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			f := newFakeSsh(t)
			local, localArgv := scpPodman(t, tc.driver, 0)
			far, _ := scpPodman(t, "vfs", 0)
			t.Setenv(fakessh.EnvFar, "OCI_DISTPROXY_PODMAN_BIN="+far+
				"\nXDG_CACHE_HOME="+t.TempDir())

			code, stderr := executeScp(t,
				"scp", "pull", "--ssh-bin", f.bin, "--remote-bin", f.farBin,
				"--podman-bin", local, "fake-host", "docker.io/example/app:v1",
				"docker.io/example/db:v1",
			)
			if code != 0 {
				t.Fatalf("scp pull = %d; stderr:\n%s", code, stderr)
			}

			if n := strings.Count(stderr, "pulls whole layers"); n != tc.want {
				t.Errorf("stderr holds %d notes, want %d:\n%s", n, tc.want, stderr)
			}

			if got := readArgv(t, localArgv); !slices.Contains(got, "docker.io/example/db:v1") {
				t.Errorf("local podman arguments = %q, want both refs", got)
			}
		})
	}
}

// executeScp runs the command tree with args and returns the exit code of
// the program and its stderr.
func executeScp(t *testing.T, args ...string) (int, string) {
	t.Helper()

	var stderr bytes.Buffer

	root := rootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml")}, args...))

	if err := root.ExecuteContext(t.Context()); err != nil {
		return cli.Exit(&stderr, err), stderr.String()
	}

	return 0, stderr.String()
}

// scpPodman writes a fake podman that answers podman info as a local podman
// with the storage driver driver, and records the arguments of any other
// command into argv before it exits with exitCode.
func scpPodman(t *testing.T, driver string, exitCode int) (bin, argv string) {
	t.Helper()

	dir := t.TempDir()
	argv = filepath.Join(dir, "argv")

	bin = writeScript(t, filepath.Join(dir, "podman"),
		"if [ \"$1\" = info ]; then\n"+
			"  case \"$3\" in *GraphDriverName*) echo "+driver+";; *) echo false;; esac\n"+
			"  exit 0\n"+
			"fi\n"+
			"printf '%s\\0' \"$@\" > "+shellWord(argv)+"\n"+
			"exit "+strconv.Itoa(exitCode)+"\n")

	return bin, argv
}

// writeScript writes an executable sh script with body to name.
func writeScript(t *testing.T, name, body string) string {
	t.Helper()

	if err := os.WriteFile(name, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}

	return name
}

// shellWord quotes s as one word of sh.
func shellWord(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
