package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// childProcess is one run of an external tool that a wrapper hands a
// session to, such as podman or skopeo.
type childProcess struct {
	// name prefixes the errors, e.g. "podman".
	name string
	bin  string
	args []string
	// env is the environment of the child. Nil passes the environment of
	// this process.
	env []string
	// The standard streams. An *os.File passes to the child as it is, so a
	// terminal stays a terminal.
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	// termGrace and killGrace are the waits of waitChild after ctx ended.
	termGrace time.Duration
	killGrace time.Duration
}

// lookBin resolves the executable bin of the tool name. settings names where
// the user sets bin.
func lookBin(name, bin, settings string) (string, error) {
	if bin == "" {
		return "", fmt.Errorf("%s: no %s executable: set %s", name, name, settings)
	}

	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%s: %s executable %q: %w: set %s", name, name, bin, err, settings)
	}

	return path, nil
}

// childWaitDelay bounds the wait for the standard streams after the child
// exits. A stream that is no *os.File goes through a pipe, and a process the
// child leaves behind could hold the pipe open forever.
const childWaitDelay = 5 * time.Second

// runChild runs c and returns its exit code. The error reports a child that
// does not start or whose end is unknown.
func runChild(ctx context.Context, c childProcess) (int, error) {
	end, err := runChildEnd(ctx, c)

	return end.code, err
}

// childEnd is how a child ended.
type childEnd struct {
	// code is the exit status, or 128 plus the number of the signal that
	// ended the child, as a shell reports it.
	code int
	// signal is the signal that ended the child, 0 when the child exited.
	// A caller that must tell a verdict of the child from its death reads
	// it, because an exit status of 128 or more may be the child's own.
	signal syscall.Signal
}

// runChildEnd runs c and returns how it ended. The error reports a child
// that does not start or whose end is unknown.
func runChildEnd(ctx context.Context, c childProcess) (childEnd, error) {
	cmd := exec.Command(c.bin, c.args...)
	cmd.Env = c.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.stdin, c.stdout, c.stderr
	cmd.WaitDelay = childWaitDelay

	if err := cmd.Start(); err != nil {
		return childEnd{}, fmt.Errorf("%s: start %s: %w", c.name, c.bin, err)
	}

	waitErr := waitChild(ctx, cmd, c.termGrace, c.killGrace)

	return endOfChild(c.name, c.bin, cmd.ProcessState, waitErr)
}

// waitChild waits for the started cmd. After ctx ends it waits termGrace
// more, then sends SIGTERM, and after killGrace more it kills cmd.
//
// The wrapper does not forward the signal that ended ctx at once. The child
// runs in the foreground process group of the terminal, so Ctrl-C reaches
// the child directly, and a second signal would cut short what the child
// does on the first one. A SIGTERM sent to the wrapper alone reaches the
// child after termGrace.
func waitChild(ctx context.Context, cmd *exec.Cmd, termGrace, killGrace time.Duration) error {
	done := make(chan error, 1)

	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}

	for _, step := range []struct {
		after  time.Duration
		signal func() error
	}{
		{termGrace, func() error { return cmd.Process.Signal(syscall.SIGTERM) }},
		{killGrace, cmd.Process.Kill},
	} {
		timer := time.NewTimer(step.after)

		select {
		case err := <-done:
			timer.Stop()
			return err
		case <-timer.C:
		}

		// The process may exit between the timer and the signal, and Wait
		// then reports how it ended.
		_ = step.signal()
	}

	return <-done
}

// endOfChild turns the state of the exited child into its childEnd.
func endOfChild(name, bin string, state *os.ProcessState, waitErr error) (childEnd, error) {
	// An exit status other than 0 arrives as *exec.ExitError. ErrWaitDelay
	// reports a standard stream that stayed open after the child exited, and
	// the child has an exit status then too.
	_, exited := errors.AsType[*exec.ExitError](waitErr)
	if state == nil || waitErr != nil && !exited && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return childEnd{}, fmt.Errorf("%s: wait for %s: %w", name, bin, waitErr)
	}

	if status, ok := state.Sys().(interface {
		Signaled() bool
		Signal() syscall.Signal
	}); ok && status.Signaled() {
		return childEnd{code: 128 + int(status.Signal()), signal: status.Signal()}, nil
	}

	return childEnd{code: state.ExitCode()}, nil
}
