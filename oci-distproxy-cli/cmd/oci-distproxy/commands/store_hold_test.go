//go:build linux || darwin

package commands

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestStoreHoldBlocksWriter(t *testing.T) {
	dir := t.TempDir()

	first := startCli(t, "store", "hold", "--dir", dir)
	assertHoldLine(t, first.line(t), dir)

	second := startCli(t, "store", "hold", "--dir", dir)
	second.waitNote(t, dir)

	first.closeStdin(t)

	if code := first.wait(t); code != 0 {
		t.Errorf("first store hold exited with %d", code)
	}

	if rest := first.restStdout(); rest != "" {
		t.Errorf("stdout of the first store hold after its line = %q, want nothing", rest)
	}

	assertHoldLine(t, second.line(t), dir)
	second.closeStdin(t)

	if code := second.wait(t); code != 0 {
		t.Errorf("second store hold exited with %d", code)
	}

	if n := strings.Count(second.stderrText(), "note: "); n != 1 {
		t.Errorf("stderr of the waiting store hold = %q, want one note", second.stderrText())
	}

	assertNoEntries(t, dir)
}

func TestStoreHoldReadersShare(t *testing.T) {
	dir := t.TempDir()

	readers := []*cliProc{
		startCli(t, "store", "hold", "--read-only", "--dir", dir),
		startCli(t, "store", "hold", "--read-only", "--dir", dir),
	}

	// The second reader prints its line while the first still holds the
	// lock.
	for _, r := range readers {
		assertHoldLine(t, r.line(t), dir)
	}

	writer := startCli(t, "store", "hold", "--dir", dir)
	writer.waitNote(t, dir)

	for _, r := range readers {
		r.closeStdin(t)

		if code := r.wait(t); code != 0 {
			t.Errorf("reader exited with %d", code)
		}
	}

	assertHoldLine(t, writer.line(t), dir)
	writer.closeStdin(t)

	if code := writer.wait(t); code != 0 {
		t.Errorf("writer exited with %d", code)
	}

	assertNoEntries(t, dir)
}

// TestInterruptEndsLockWait interrupts commands that wait for the lock of a
// store directory. The test binary runs them through cli.Main, as main does,
// so the exit code is the one of the program.
func TestInterruptEndsLockWait(t *testing.T) {
	podman, _ := recordingPodman(t, 0)
	child, _ := recordingPodman(t, 0)
	image := "registry.corp:5000/team/app:v1"
	ssh := newFakeSsh(t)

	for _, tc := range []struct {
		name string
		args func(dir string) []string
		want int
	}{
		{
			"store hold",
			func(dir string) []string { return []string{"store", "hold", "--read-only", "--dir", dir} },
			cli.SkopeoWrapperFailure,
		},
		{
			"podman push",
			func(dir string) []string {
				return []string{
					"podman", "push", "--dir", dir, "--podman-bin", podman,
					"docker.io/example/app:v1",
				}
			},
			cli.PodmanWrapperFailure,
		},
		{
			// store hold on the far node waits and prints the note.
			"podman push --ssh",
			func(dir string) []string {
				return []string{
					"podman", "push", "--ssh", "fake-host:" + dir, "--ssh-bin", ssh.bin,
					"--remote-bin", ssh.farBin, "--podman-bin", podman, "docker.io/example/app:v1",
				}
			},
			cli.PodmanWrapperFailure,
		},
		{
			"gpg verify",
			func(dir string) []string {
				return []string{
					"gpg", "verify", "--skopeo-bin", child, "--fingerprint", gpgCommandKey,
					"--dir", dir, image,
				}
			},
			cli.SkopeoWrapperFailure,
		},
		{
			"oras discover",
			func(dir string) []string {
				return []string{"oras", "discover", "--oras-bin", child, "--dir", dir, image}
			},
			cli.SkopeoWrapperFailure,
		},
		{
			"skopeo copy",
			func(dir string) []string {
				return []string{
					"skopeo", "copy", "--skopeo-bin", child, "--src-dir", dir, "--dest-remote", image,
				}
			},
			cli.SkopeoWrapperFailure,
		},
		{
			"oras cp",
			func(dir string) []string {
				return []string{
					"oras", "cp", "--oras-bin", child, "--src-dir", dir, "--dest-dir", t.TempDir(),
					image,
				}
			},
			cli.SkopeoWrapperFailure,
		},
		{
			// serve and prune are no wrappers, and any failure of them exits
			// with 1.
			"serve",
			func(dir string) []string {
				return []string{"serve", "--dir", dir, "--addr", "127.0.0.1:0"}
			},
			1,
		},
		{
			"prune",
			func(dir string) []string { return []string{"prune", "--dir", dir, "--layout", "flat"} },
			1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			holder := startCli(t, "store", "hold", "--dir", dir)
			assertHoldLine(t, holder.line(t), dir)

			waiter := startCli(t, tc.args(dir)...)
			waiter.waitNote(t, dir)

			if err := waiter.cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}

			if code := waiter.wait(t); code != tc.want {
				t.Errorf("interrupted %s exited with %d, want %d; stderr:\n%s",
					tc.name, code, tc.want, waiter.stderrText())
			}

			if rest := waiter.restStdout(); rest != "" {
				t.Errorf("stdout of the interrupted %s = %q, want nothing", tc.name, rest)
			}

			if !strings.Contains(waiter.stderrText(), "signal") {
				t.Errorf("stderr of the interrupted %s = %q, want the signal",
					tc.name, waiter.stderrText())
			}
		})
	}
}

// TestOppositeCopiesFinish runs two copies between the same two store
// directories in opposite directions. Readers hold both directories, so
// both copies wait for the exclusive lock of their destination. A copy that
// held its source while it waited out of order would deadlock with the
// other one once the readers leave.
func TestOppositeCopiesFinish(t *testing.T) {
	bin, _ := recordingPodman(t, 0)
	image := "registry.corp:5000/team/app:v1"

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"skopeo copy", []string{"skopeo", "copy", "--skopeo-bin", bin}},
		{"oras cp", []string{"oras", "cp", "--oras-bin", bin}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// skopeo copy lists the referrers of the image in the source after
			// the copy, so both stores hold it.
			a, b := gpgCommandStore(t), gpgCommandStore(t)

			var readers []*cliProc

			for _, dir := range []string{a, b} {
				r := startCli(t, "store", "hold", "--read-only", "--dir", dir)
				assertHoldLine(t, r.line(t), dir)
				readers = append(readers, r)
			}

			copies := []*cliProc{
				startCli(
					t,
					append(slices.Clone(tc.args), "--src-dir", a, "--dest-dir", b, image)...),
				startCli(
					t,
					append(slices.Clone(tc.args), "--src-dir", b, "--dest-dir", a, image)...),
			}

			copies[0].waitNote(t, b)
			copies[1].waitNote(t, a)

			for _, r := range readers {
				r.closeStdin(t)

				if code := r.wait(t); code != 0 {
					t.Errorf("reader exited with %d", code)
				}
			}

			for _, c := range copies {
				if code := c.wait(t); code != 0 {
					t.Errorf("%q exited with %d; stderr:\n%s", c.cmd.Args, code, c.stderrText())
				}
			}
		})
	}
}

func TestStoreHoldInterruptEndsHold(t *testing.T) {
	holder := startCli(t, "store", "hold", "--dir", t.TempDir())
	holder.line(t)

	if err := holder.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}

	if code := holder.wait(t); code != 0 {
		t.Errorf("interrupted store hold exited with %d, want 0", code)
	}
}

func TestPruneWaitsForStoreHold(t *testing.T) {
	dir := t.TempDir()

	holder := startCli(t, "store", "hold", "--read-only", "--dir", dir)
	assertHoldLine(t, holder.line(t), dir)

	prune := startCli(t, "prune", "--dir", dir, "--layout", "flat")
	prune.waitNote(t, dir)

	holder.closeStdin(t)

	if code := prune.wait(t); code != 0 {
		t.Errorf("prune exited with %d; stderr:\n%s", code, prune.stderrText())
	}

	if code := holder.wait(t); code != 0 {
		t.Errorf("store hold exited with %d", code)
	}
}

func TestStoreHoldStagedStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	cache := t.TempDir()
	staged := filepath.Join(cache, "oci-distproxy", "store")

	missing := startCliEnv(t, []string{"XDG_CACHE_HOME=" + cache}, "store", "hold", "--read-only")
	if code := missing.wait(t); code != cli.SkopeoWrapperFailure ||
		!strings.Contains(missing.stderrText(), staged) {
		t.Errorf(
			"read-only store hold of a missing staged store = %d, stderr %q; want %d naming %s",
			code,
			missing.stderrText(),
			cli.SkopeoWrapperFailure,
			staged,
		)
	}

	holder := startCliEnv(t, []string{"XDG_CACHE_HOME=" + cache}, "store", "hold")
	assertHoldLine(t, holder.line(t), staged)
	holder.closeStdin(t)

	if code := holder.wait(t); code != 0 {
		t.Errorf("store hold exited with %d", code)
	}
}

func TestStoreHoldRefusesOtherStores(t *testing.T) {
	err := executePodman(t, "store", "hold", "--tar", filepath.Join(t.TempDir(), "x.tar"))

	e, ok := errors.AsType[*cli.ExitCodeError](err)
	if !ok || e.Code != cli.SkopeoWrapperFailure ||
		!strings.Contains(err.Error(), "store hold takes a store directory") {
		t.Errorf("store hold --tar = %v, want a failure of the wrapper", err)
	}

	err = executePodman(t, "store", "hold", "--no-such-flag")
	if e, ok := errors.AsType[*cli.ExitCodeError](err); !ok || e.Code != cli.SkopeoWrapperFailure {
		t.Errorf("store hold with an unknown flag = %v, want a failure of the wrapper", err)
	}

	err = executePodman(t, "store", "hold", "extra")
	if e, ok := errors.AsType[*cli.ExitCodeError](err); !ok || e.Code != cli.SkopeoWrapperFailure {
		t.Errorf("store hold with an argument = %v, want a failure of the wrapper", err)
	}
}

// cliProcTimeout bounds every wait of a test for a process. It is no
// synchronisation: each wait ends at a line or an exit of the process.
const cliProcTimeout = 30 * time.Second

// cliProc is oci-distproxy run as another process by the test binary.
type cliProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	// stderrLines receives each line of stderr. It is closed at EOF.
	stderrLines chan string
	stderr      strings.Builder
	// rest is what stdout carried after the last line read, up to EOF.
	rest   string
	exited chan struct{}
}

func startCli(t *testing.T, args ...string) *cliProc {
	t.Helper()

	return startCliEnv(t, nil, args...)
}

// startCliEnv starts the test binary as oci-distproxy with args and env
// added to the environment of the test. The cleanup closes stdin and kills
// a process that has not exited.
func startCliEnv(t *testing.T, env []string, args ...string) *cliProc {
	t.Helper()

	return startCliProc(t, env, false, args...)
}

// startCliGroup is startCli in a process group of its own, which the
// children of the process join, as a shell starts a job in a terminal.
// interruptGroup then interrupts the group as Ctrl-C does.
func startCliGroup(t *testing.T, args ...string) *cliProc {
	t.Helper()

	return startCliProc(t, nil, true, args...)
}

func startCliProc(t *testing.T, env []string, group bool, args ...string) *cliProc {
	t.Helper()

	args = append([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml")}, args...)

	cmd := exec.Command(os.Args[0], args...)

	cmd.Env = append(append(os.Environ(), runCliEnv+"=1"), env...)
	if group {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	if group {
		// The cleanup below runs first and ends the process. A child that
		// outlives it would keep the pipes of the test open.
		t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	}

	p := &cliProc{
		cmd:         cmd,
		stdin:       stdin,
		stdout:      bufio.NewReader(stdout),
		stderrLines: make(chan string, 16),
		exited:      make(chan struct{}),
	}

	stderrDone := make(chan struct{})

	go func() {
		defer close(stderrDone)
		defer close(p.stderrLines)

		s := bufio.NewScanner(stderr)
		for s.Scan() {
			p.stderrLines <- s.Text()
		}
	}()

	t.Cleanup(func() {
		_ = p.stdin.Close()

		select {
		case <-p.exited:
		default:
			_ = cmd.Process.Kill()

			<-stderrDone

			_ = cmd.Wait()
		}
	})

	return p
}

// line reads one line of stdout.
func (p *cliProc) line(t *testing.T) string {
	t.Helper()

	type result struct {
		line string
		err  error
	}

	got := make(chan result, 1)

	go func() {
		line, err := p.stdout.ReadString('\n')
		got <- result{line, err}
	}()

	select {
	case r := <-got:
		if r.err != nil {
			t.Fatalf("read stdout of %q: %q, %v; stderr:\n%s",
				p.cmd.Args, r.line, r.err, p.drainStderr())
		}

		return r.line
	case <-time.After(cliProcTimeout):
		t.Fatalf("%q printed no line on stdout", p.cmd.Args)
		return ""
	}
}

// waitNote waits for the note about the lock of dir on stderr.
func (p *cliProc) waitNote(t *testing.T, dir string) {
	t.Helper()

	timeout := time.After(cliProcTimeout)

	for {
		select {
		case l, ok := <-p.stderrLines:
			if !ok {
				t.Fatalf(
					"%q ended stderr without a note; stderr:\n%s",
					p.cmd.Args,
					p.stderr.String(),
				)
			}

			p.stderr.WriteString(l + "\n")

			if strings.HasPrefix(l, "note: ") && strings.Contains(l, dir) {
				return
			}
		case <-timeout:
			t.Fatalf("%q printed no note; stderr:\n%s", p.cmd.Args, p.stderr.String())
		}
	}
}

// interruptGroup sends SIGINT to the process group of a process of
// startCliGroup.
func (p *cliProc) interruptGroup(t *testing.T) {
	t.Helper()

	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
}

func (p *cliProc) closeStdin(t *testing.T) {
	t.Helper()

	if err := p.stdin.Close(); err != nil {
		t.Fatal(err)
	}
}

// wait waits for the exit and returns the exit code. stderrText then holds
// all of stderr, and restStdout the rest of stdout.
func (p *cliProc) wait(t *testing.T) int {
	t.Helper()

	done := make(chan error, 1)

	// Wait closes the pipes, so both are read to EOF before it.
	go func() {
		p.drainStderr()

		b, err := io.ReadAll(p.stdout)
		p.rest = string(b)

		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(cliProcTimeout):
		t.Fatalf("%q did not exit", p.cmd.Args)
	}

	err := p.cmd.Wait()
	close(p.exited)

	if e, ok := errors.AsType[*exec.ExitError](err); ok {
		return e.ExitCode()
	}

	if err != nil {
		t.Fatal(err)
	}

	return 0
}

// drainStderr reads stderr to EOF and returns all of it.
func (p *cliProc) drainStderr() string {
	for l := range p.stderrLines {
		p.stderr.WriteString(l + "\n")
	}

	return p.stderr.String()
}

func (p *cliProc) stderrText() string {
	return p.stderr.String()
}

// restStdout returns what stdout carried after the last line read. It is
// complete after wait.
func (p *cliProc) restStdout() string {
	return p.rest
}

// assertHoldLine checks that line is exactly the JSON line of store hold
// for dir.
func assertHoldLine(t *testing.T, line, dir string) {
	t.Helper()

	want, err := json.Marshal(distproxy.StoreHoldLine{Version: distproxy.Version(), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}

	if line != string(want)+"\n" {
		t.Errorf("store hold line = %q, want %q", line, string(want)+"\n")
	}
}

func assertNoEntries(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 0 {
		t.Errorf("%s holds %v, want nothing", dir, entries)
	}
}
