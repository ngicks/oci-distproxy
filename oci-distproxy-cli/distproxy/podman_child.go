package distproxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// runPodmanOnce runs bin with args and conf as its registries.conf, and
// returns its exit code.
func runPodmanOnce(
	ctx context.Context,
	bin, conf string,
	args []string,
	run PodmanRun,
	plan podmanPlan,
) (int, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = podmanEnv(os.Environ(), conf)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = run.Stdin, run.Stdout, run.Stderr
	cmd.WaitDelay = podmanWaitDelay

	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("podman: start %s: %w", bin, err)
	}

	waitErr := waitPodman(ctx, cmd, cmp.Or(plan.termGrace, podmanTermGrace),
		cmp.Or(plan.killGrace, podmanKillGrace))

	return podmanExitCode(bin, cmd.ProcessState, waitErr)
}

// podmanEnv returns environ with CONTAINERS_REGISTRIES_CONF set to conf.
// It drops CONTAINERS_REGISTRIES_CONF_OVERRIDE, because podman merges that
// file on top of conf and it could undo the redirects and the blocks.
func podmanEnv(environ []string, conf string) []string {
	env := make([]string, 0, len(environ)+1)

	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CONTAINERS_REGISTRIES_CONF" || name == "CONTAINERS_REGISTRIES_CONF_OVERRIDE" {
			continue
		}

		env = append(env, kv)
	}

	return append(env, "CONTAINERS_REGISTRIES_CONF="+conf)
}

// waitPodman waits for the started cmd. After ctx ends it waits termGrace
// more, then sends SIGTERM, and after killGrace more it kills cmd.
//
// The wrapper does not forward the signal that ended ctx at once. podman
// runs in the foreground process group of the terminal, so Ctrl-C reaches
// podman directly, and a second signal would cut short what podman does on
// the first one. A SIGTERM sent to the wrapper alone reaches podman after
// termGrace.
func waitPodman(ctx context.Context, cmd *exec.Cmd, termGrace, killGrace time.Duration) error {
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

// podmanExitCode turns the end of podman into its exit code. A signal that
// ended podman gives 128 plus the signal number, as a shell reports it.
func podmanExitCode(bin string, state *os.ProcessState, waitErr error) (int, error) {
	// An exit status other than 0 arrives as *exec.ExitError. ErrWaitDelay
	// reports a standard stream that stayed open after podman exited, and
	// podman has an exit status then too.
	_, exited := errors.AsType[*exec.ExitError](waitErr)
	if state == nil || waitErr != nil && !exited && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return 0, fmt.Errorf("podman: wait for %s: %w", bin, waitErr)
	}

	if status, ok := state.Sys().(interface {
		Signaled() bool
		Signal() syscall.Signal
	}); ok && status.Signaled() {
		return 128 + int(status.Signal()), nil
	}

	return state.ExitCode(), nil
}
