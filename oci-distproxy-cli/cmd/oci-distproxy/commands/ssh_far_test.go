//go:build linux || darwin

package commands

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/fakessh"
)

// TestSshOpenInterruptedDuringFarLockWait interrupts serve --ssh as Ctrl-C
// does while the far store hold waits for the lock. The far node, as under a
// real sshd, gets no signal. The far hold ends while the lock is still
// taken, so it never takes the lock later.
func TestSshOpenInterruptedDuringFarLockWait(t *testing.T) {
	f := newFakeSsh(t)
	farPids := f.sshd(t)
	far := t.TempDir()

	holder := startCli(t, "store", "hold", "--dir", far)
	holder.line(t)

	p := startCliGroup(t,
		"serve", "--ssh", "fake-host:"+far, "--ssh-bin", f.bin, "--remote-bin", f.farBin,
	)
	p.waitNote(t, far)
	p.interruptGroup(t)

	if code := p.wait(t); code == 0 {
		t.Errorf("serve interrupted during the far lock wait exited with 0; stderr:\n%s",
			p.stderrText())
	}

	waitFarGone(t, farPids, 1)

	holder.closeStdin(t)

	if code := holder.wait(t); code != 0 {
		t.Fatalf("store hold exited with %d; stderr:\n%s", code, holder.stderrText())
	}

	assertLockFree(t, far)
}

// TestServeSshInterruptedFromTerminal interrupts serve --ssh as Ctrl-C does.
// The interrupt also ends both ssh commands, and serve stops cleanly.
func TestServeSshInterruptedFromTerminal(t *testing.T) {
	f := newFakeSsh(t)
	farPids := f.sshd(t)
	far := t.TempDir()

	p := startCliGroup(t,
		"serve", "--ssh", "fake-host:"+far, "--ssh-bin", f.bin, "--remote-bin", f.farBin,
		"--addr", "127.0.0.1:0",
	)
	p.waitStderr(t, "listening on ")
	p.interruptGroup(t)

	if code := p.wait(t); code != 0 {
		t.Errorf("interrupted serve --ssh exited with %d, want 0; stderr:\n%s",
			code, p.stderrText())
	}

	f.assertGone(t, 2)
	waitFarGone(t, farPids, 1)
	assertLockFree(t, far)
}

// TestPodmanPushSshInterruptedFromTerminal interrupts podman push --ssh as
// Ctrl-C does while podman runs. The interrupt also ends both ssh commands,
// and the wrapper exits with the status of the podman that the interrupt
// ended.
func TestPodmanPushSshInterruptedFromTerminal(t *testing.T) {
	f := newFakeSsh(t)
	farPids := f.sshd(t)
	far := t.TempDir()
	podmanBin, ready, podmanPid := sleepingPodman(t)

	p := startCliGroup(t,
		"podman", "push", "--podman-bin", podmanBin, "--ssh", "fake-host:"+far,
		"--ssh-bin", f.bin, "--remote-bin", f.farBin, "docker.io/example/app:v1",
	)

	if !waitForPath(ready) {
		t.Fatalf("podman did not start; stderr:\n%s", p.drainStderr())
	}

	p.interruptGroup(t)

	if code, want := p.wait(t), 128+int(syscall.SIGINT); code != want {
		t.Errorf("interrupted podman push --ssh exited with %d, want %d; stderr:\n%s",
			code, want, p.stderrText())
	}

	if strings.Contains(p.stderrText(), "exited with status") {
		t.Errorf("stderr of the interrupted podman push --ssh names an ssh status:\n%s",
			p.stderrText())
	}

	waitFarGone(t, podmanPid, 1)
	f.assertGone(t, 2)
	waitFarGone(t, farPids, 1)
	assertLockFree(t, far)
}

// TestScpInterruptEndsFarPodman interrupts scp as Ctrl-C does while the
// podman of the far node runs. The far podman ends, and the far lock is
// free afterwards.
func TestScpInterruptEndsFarPodman(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory of the far node on Linux only")
	}

	for _, verb := range []string{"pull", "push"} {
		t.Run(verb, func(t *testing.T) {
			f := newFakeSsh(t)
			farPids := f.sshd(t)
			farCache := t.TempDir()
			staged := filepath.Join(farCache, "oci-distproxy", "store")
			farPodman, ready, podmanPid := sleepingPodman(t)
			local, localArgv := scpPodman(t, "vfs", 0)
			t.Setenv(fakessh.EnvFar,
				"OCI_DISTPROXY_PODMAN_BIN="+farPodman+"\nXDG_CACHE_HOME="+farCache)

			// The far pull of scp push runs podman only for a tag that the
			// staged store holds. The fake local push writes nothing.
			ref := "registry.corp:5000/team/app:v1"

			if verb == "push" {
				writeTestImage(t, staged)
			}

			p := startCliGroup(t,
				"scp", verb, "--ssh-bin", f.bin, "--remote-bin", f.farBin, "--podman-bin", local,
				"fake-host", ref,
			)

			if !waitForPath(ready) {
				t.Fatalf("the far podman did not start; stderr:\n%s", p.drainStderr())
			}

			p.interruptGroup(t)

			if code := p.wait(t); code != cli.PodmanWrapperFailure {
				t.Errorf("interrupted scp %s exited with %d, want %d; stderr:\n%s",
					verb, code, cli.PodmanWrapperFailure, p.stderrText())
			}

			waitFarGone(t, podmanPid, 1)
			// pull: scp far push. push: store hold, scp far pull.
			waitFarGone(t, farPids, map[string]int{"pull": 1, "push": 2}[verb])
			assertLockFree(t, staged)

			if _, err := os.Stat(localArgv); verb == "pull" && err == nil {
				t.Error("the local podman pulled after the interrupt")
			}
		})
	}
}

// TestFarStoreSettingsLeaveTheFarStore gives the far node a store in its
// config file or its environment. --ssh and scp still read and write the
// staged store of the far node or the directory that --ssh names.
func TestFarStoreSettingsLeaveTheFarStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory of the far node on Linux only")
	}

	for _, setting := range []struct {
		name string
		// far returns the lines of fakessh.EnvFar beside XDG_CACHE_HOME. decoy
		// is a path that no command may create.
		far func(t *testing.T, decoy string) string
	}{
		{"config store.dir", func(t *testing.T, decoy string) string {
			return "OCI_DISTPROXY_CONF=" + writeFarConfig(t, "store:\n  dir: "+decoy+"\n")
		}},
		{"config store.tar", func(t *testing.T, decoy string) string {
			return "OCI_DISTPROXY_CONF=" + writeFarConfig(t, "store:\n  tar: "+decoy+"\n")
		}},
		{"config store.layout", func(t *testing.T, _ string) string {
			return "OCI_DISTPROXY_CONF=" + writeFarConfig(t, "store:\n  layout: flat\n")
		}},
		{"env store.dir", func(_ *testing.T, decoy string) string {
			return "OCI_DISTPROXY_STORE_DIR=" + decoy
		}},
		{"env store.layout", func(_ *testing.T, _ string) string {
			return "OCI_DISTPROXY_STORE_LAYOUT=modified-oci"
		}},
	} {
		for _, run := range []struct {
			name string
			// args returns the command line and the store directory of the
			// far node it must create.
			args func(f fakeSsh, farPodman, staged, dir string) ([]string, string)
		}{
			{"--ssh host", func(f fakeSsh, farPodman, staged, _ string) ([]string, string) {
				return []string{
					"podman", "push", "--podman-bin", farPodman, "--ssh", "fake-host",
					"--ssh-bin", f.bin, "--remote-bin", f.farBin, "docker.io/example/app:v1",
				}, staged
			}},
			{"--ssh host:dir", func(f fakeSsh, farPodman, _, dir string) ([]string, string) {
				return []string{
					"podman", "push", "--podman-bin", farPodman, "--ssh", "fake-host:" + dir,
					"--ssh-bin", f.bin, "--remote-bin", f.farBin, "docker.io/example/app:v1",
				}, dir
			}},
			{"scp pull", func(f fakeSsh, farPodman, staged, _ string) ([]string, string) {
				return []string{
					"scp", "pull", "--podman-bin", farPodman, "--ssh-bin", f.bin,
					"--remote-bin", f.farBin, "fake-host", "docker.io/example/app:v1",
				}, staged
			}},
			{"scp push", func(f fakeSsh, farPodman, staged, _ string) ([]string, string) {
				return []string{
					"scp", "push", "--podman-bin", farPodman, "--ssh-bin", f.bin,
					"--remote-bin", f.farBin, "fake-host", "docker.io/example/app:v1",
				}, staged
			}},
		} {
			t.Run(setting.name+" "+run.name, func(t *testing.T) {
				f := newFakeSsh(t)
				farCache, decoy := t.TempDir(), filepath.Join(t.TempDir(), "decoy")
				staged := filepath.Join(farCache, "oci-distproxy", "store")
				dir := filepath.Join(t.TempDir(), "far")
				podman, _ := scpPodman(t, "vfs", 0)

				// The far node must never run the podman of the user.
				t.Setenv(fakessh.EnvFar, setting.far(t, decoy)+"\nXDG_CACHE_HOME="+farCache+
					"\nOCI_DISTPROXY_PODMAN_BIN="+podman)

				args, want := run.args(f, podman, staged, dir)

				code, stderr := executeScp(t, args...)
				if code != 0 {
					t.Fatalf("%q = %d; stderr:\n%s", args, code, stderr)
				}

				if _, err := os.Stat(want); err != nil {
					t.Errorf("the far store directory %s is missing: %v", want, err)
				}

				if _, err := os.Stat(decoy); err == nil {
					t.Errorf("a command created the store %s of the far settings", decoy)
				}
			})
		}
	}
}

// TestFarStagedDir gives the far node staged.dir and store.dir in its config
// file. --ssh <host> and scp use the far staged.dir and leave store.dir and
// the far user cache directory alone. --ssh <host>:<dir> still uses <dir>.
func TestFarStagedDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory of the far node on Linux only")
	}

	for _, run := range []struct {
		name string
		// args returns the command line and the store directory of the far
		// node it must create.
		args func(f fakeSsh, podman, staged, dir string) ([]string, string)
	}{
		{"--ssh host", func(f fakeSsh, podman, staged, _ string) ([]string, string) {
			return []string{
				"podman", "push", "--podman-bin", podman, "--ssh", "fake-host",
				"--ssh-bin", f.bin, "--remote-bin", f.farBin, "docker.io/example/app:v1",
			}, staged
		}},
		{"--ssh host:dir", func(f fakeSsh, podman, _, dir string) ([]string, string) {
			return []string{
				"podman", "push", "--podman-bin", podman, "--ssh", "fake-host:" + dir,
				"--ssh-bin", f.bin, "--remote-bin", f.farBin, "docker.io/example/app:v1",
			}, dir
		}},
		{"scp pull", func(f fakeSsh, podman, staged, _ string) ([]string, string) {
			return []string{
				"scp", "pull", "--podman-bin", podman, "--ssh-bin", f.bin,
				"--remote-bin", f.farBin, "fake-host", "docker.io/example/app:v1",
			}, staged
		}},
		{"scp push", func(f fakeSsh, podman, staged, _ string) ([]string, string) {
			return []string{
				"scp", "push", "--podman-bin", podman, "--ssh-bin", f.bin,
				"--remote-bin", f.farBin, "fake-host", "docker.io/example/app:v1",
			}, staged
		}},
	} {
		t.Run(run.name, func(t *testing.T) {
			f := newFakeSsh(t)
			farCache, root := t.TempDir(), t.TempDir()
			staged, decoy := filepath.Join(root, "staged"), filepath.Join(root, "decoy")
			dir := filepath.Join(t.TempDir(), "far")
			local, _ := scpPodman(t, "vfs", 0)
			far, _ := scpPodman(t, "vfs", 0)
			farConfig := writeFarConfig(t,
				"staged:\n  dir: "+staged+"\nstore:\n  dir: "+decoy+"\n")

			// The far node must never run the podman of the user.
			t.Setenv(fakessh.EnvFar, "OCI_DISTPROXY_CONF="+farConfig+
				"\nXDG_CACHE_HOME="+farCache+"\nOCI_DISTPROXY_PODMAN_BIN="+far)

			args, want := run.args(f, local, staged, dir)

			code, stderr := executeScp(t, args...)
			if code != 0 {
				t.Fatalf("%q = %d; stderr:\n%s", args, code, stderr)
			}

			if info, err := os.Stat(want); err != nil || !info.IsDir() {
				t.Errorf("the far store directory %s: %v, want a directory", want, err)
			}

			for _, other := range []string{staged, decoy, dir} {
				if _, err := os.Stat(other); other != want && !errors.Is(err, os.ErrNotExist) {
					t.Errorf("a command created %s: %v", other, err)
				}
			}

			if entries, err := os.ReadDir(farCache); err != nil || len(entries) != 0 {
				t.Errorf("the far user cache directory holds %v, %v; want nothing", entries, err)
			}
		})
	}
}

// TestScpOldFarBinary runs scp against far binaries that know neither scp
// far nor --store-flags-only of store hold: one prints the help of its
// parent command and exits with 0, as an old oci-distproxy does, and one
// names the unknown command. scp pull meets it with scp far push, and scp
// push with store hold.
func TestScpOldFarBinary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script string
	}{
		{"help", "echo 'scp copies images between nodes'\nexit 0\n"},
		{
			"unknown command",
			"echo 'error: unknown command \"far\" for \"oci-distproxy scp\"' >&2\nexit 1\n",
		},
	} {
		for _, verb := range []string{"pull", "push"} {
			t.Run(tc.name+" "+verb, func(t *testing.T) {
				f := newFakeSsh(t)
				old := writeScript(t, filepath.Join(f.farDir, "old"), tc.script)
				local, localArgv := scpPodman(t, "vfs", 0)
				t.Setenv(fakessh.EnvFar, "XDG_CACHE_HOME="+t.TempDir())

				code, stderr := executeScp(t,
					"scp", verb, "--ssh-bin", f.bin, "--remote-bin", old, "--podman-bin", local,
					"fake-host", "docker.io/example/app:v1",
				)

				if code != cli.PodmanWrapperFailure ||
					!strings.Contains(stderr, "too old for this command") ||
					!strings.Contains(stderr, "--remote-bin") || !strings.Contains(stderr, old) {
					t.Errorf("scp %s = %d, %q; want %d and the far binary named too old",
						verb, code, stderr, cli.PodmanWrapperFailure)
				}

				if _, err := os.Stat(localArgv); err == nil {
					t.Error("the local podman ran")
				}
			})
		}
	}
}

// waitStderr waits for a line of stderr that holds text.
func (p *cliProc) waitStderr(t *testing.T, text string) {
	t.Helper()

	timeout := time.After(cliProcTimeout)

	for {
		select {
		case l, ok := <-p.stderrLines:
			if !ok {
				t.Fatalf(
					"%q ended stderr without %q; stderr:\n%s",
					p.cmd.Args,
					text,
					p.stderr.String(),
				)
			}

			p.stderr.WriteString(l + "\n")

			if strings.Contains(l, text) {
				return
			}
		case <-timeout:
			t.Fatalf("%q printed no %q; stderr:\n%s", p.cmd.Args, text, p.stderr.String())
		}
	}
}

// sshd makes the fake ssh behave as under a real sshd and returns the file
// that gets the process id of each far command.
func (f fakeSsh) sshd(t *testing.T) string {
	t.Helper()

	pids := filepath.Join(t.TempDir(), "far-pids")
	t.Setenv(fakessh.EnvSshd, "1")
	t.Setenv(fakessh.EnvFarPids, pids)

	// A far command that a failed test leaves behind would hold the lock of
	// a temporary directory.
	t.Cleanup(func() {
		for _, pid := range readPids(t, pids) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	return pids
}

// waitFarGone waits until want processes are named in the file pids and
// none of them exists any more. The far node ends its commands after the
// local side exits, so the wait polls.
func waitFarGone(t *testing.T, pids string, want int) {
	t.Helper()

	deadline := time.Now().Add(cliProcTimeout)

	for {
		got := readPids(t, pids)

		alive := slices.DeleteFunc(
			slices.Clone(got),
			func(pid int) bool { return !processAlive(pid) },
		)
		if len(got) == want && len(alive) == 0 {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf(
				"far processes %v, of which %v are alive; want %d, none alive",
				got,
				alive,
				want,
			)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func readPids(t *testing.T, name string) []int {
	t.Helper()

	b, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		t.Fatal(err)
	}

	var pids []int

	for field := range strings.FieldsSeq(string(b)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}

		pids = append(pids, pid)
	}

	return pids
}

// processAlive reports a process that exists and is no zombie. A far
// command whose ssh is gone has no parent that waits for it, and it may stay
// a zombie for a while.
func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}

	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return !errors.Is(err, os.ErrNotExist) || runtime.GOOS != "linux"
	}

	// The state follows the command name, which ends with the last ")".
	_, state, _ := strings.Cut(string(stat[strings.LastIndexByte(string(stat), ')')+1:]), " ")

	return !strings.HasPrefix(state, "Z")
}

// assertLockFree takes and releases the exclusive lock of dir without a
// wait.
func assertLockFree(t *testing.T, dir string) {
	t.Helper()

	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = f.Close() }()

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("exclusive lock of %s = %v, want it free", dir, err)
	}
}

// sleepingPodman writes a fake podman that answers podman info, and for any
// other command writes its process id to pid, creates ready and sleeps.
func sleepingPodman(t *testing.T) (bin, ready, pid string) {
	t.Helper()

	dir := t.TempDir()
	ready, pid = filepath.Join(dir, "ready"), filepath.Join(dir, "pid")

	bin = writeScript(t, filepath.Join(dir, "podman"),
		"if [ \"$1\" = info ]; then\n"+
			"  case \"$3\" in *GraphDriverName*) echo vfs;; *) echo false;; esac\n"+
			"  exit 0\n"+
			"fi\n"+
			"echo $$ > "+shellWord(pid)+"\n"+
			": > "+shellWord(ready)+"\n"+
			"exec sleep 60\n")

	return bin, ready, pid
}

// writeFarConfig writes the config file of the far node.
func writeFarConfig(t *testing.T, content string) string {
	t.Helper()

	name := filepath.Join(t.TempDir(), "far.yaml")
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return name
}

// waitForPath waits up to cliProcTimeout for name to exist.
func waitForPath(name string) bool {
	deadline := time.Now().Add(cliProcTimeout)

	for time.Now().Before(deadline) {
		if _, err := os.Stat(name); err == nil {
			return true
		}

		time.Sleep(10 * time.Millisecond)
	}

	return false
}
