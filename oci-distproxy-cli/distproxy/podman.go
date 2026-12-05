package distproxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/podmanconf"
)

// PodmanConfig configures the podman wrapper.
type PodmanConfig struct {
	// Bin is the podman executable, a name looked up in PATH or a path.
	//
	//kama:partial:flag name="podman-bin", usage="podman executable"
	Bin string `json:"bin" yaml:"bin" env:"BIN"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// PodmanRun is one run of podman through RunPodman.
type PodmanRun struct {
	// Args are the podman arguments after the wrapper's own.
	Args []string
	// ReadOnly rejects every write to the store. The server is also
	// read-only when cfg.Serve.ReadOnly is set.
	ReadOnly bool
	// Stdin, Stdout and Stderr are the standard streams of podman. An
	// *os.File passes to podman as it is, so a terminal stays a terminal.
	// Stderr also receives the warnings of the wrapper and of the server
	// while podman writes to it, so a Stderr that is no *os.File must be
	// safe for concurrent use.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// RunPodman runs podman against the store of cfg and returns its exit code.
//
// It serves the store with a Session and runs cfg.Podman.Bin with run.Args.
// podman gets the environment of this process with CONTAINERS_REGISTRIES_CONF
// set to a registries.conf written for the run, and without
// CONTAINERS_REGISTRIES_CONF_OVERRIDE, which podman would merge on top of
// it. The file sends every registry host of the store to the session and
// blocks every other registry as far as podmanconf.Registries can. It lives
// in a new directory below os.TempDir, which RunPodman removes before it
// returns.
//
// A remote podman client never reads that file. RunPodman therefore asks
// podman info whether podman is remote before the session starts, and
// refuses a remote podman, an unclear answer and a leading global option of
// run.Args that selects a remote podman service.
//
// When ctx ends while podman runs, RunPodman keeps serving and waits for
// podman: the interrupt of a terminal reaches podman as well, and podman
// handles it by itself. podman gets SIGTERM if it still runs
// podmanTermGrace later, and SIGKILL podmanKillGrace after that.
//
// A podman that exits returns its exit code, or 128 plus the signal number
// when a signal ended it, with a nil error. The error reports a failure of
// the wrapper, such as a podman executable that is not found, a store that
// does not open or a podman that does not start.
func RunPodman(ctx context.Context, cfg Config, run PodmanRun) (exitCode int, err error) {
	if len(run.Args) == 0 {
		return 0, errors.New("podman: no podman command: pass the podman arguments after --")
	}

	if err := checkRemoteArgs(run.Args); err != nil {
		return 0, err
	}

	return runPodman(ctx, cfg, run, podmanPlan{
		readOnly: run.ReadOnly,
		args: func(string, *Session) ([][]string, error) {
			return [][]string{run.Args}, nil
		},
	})
}

const (
	// podmanTempPattern names the directory of the generated registries.conf.
	podmanTempPattern = "oci-distproxy-podman-*"

	// podmanTermGrace gives podman time to finish after an interrupt that
	// also reached podman, as Ctrl-C in a terminal does. podman run -it
	// handles the interrupt by itself, so the wrapper must not cut it short.
	podmanTermGrace = 10 * time.Second
	// podmanKillGrace gives podman time to stop its containers after
	// SIGTERM before SIGKILL ends it.
	podmanKillGrace = 30 * time.Second
	// podmanWaitDelay bounds the wait for the standard streams after podman
	// exits. A stream that is no *os.File goes through a pipe, and a process
	// podman leaves behind could hold the pipe open forever.
	podmanWaitDelay = 5 * time.Second
)

// podmanPlan is what a podman run through runPodman varies.
type podmanPlan struct {
	// readOnly rejects every write to the store.
	readOnly bool
	// extraHosts are registry hosts to send to the session beside the hosts
	// of the store, such as the hosts of image refs that the run writes.
	extraHosts []string
	// args returns the arguments of each podman run, in the order they run.
	// It runs once the session serves, so arguments can name addr and come
	// from the store. No arguments run no podman.
	args func(addr string, sess *Session) ([][]string, error)
	// termGrace and killGrace replace podmanTermGrace and podmanKillGrace
	// when not zero.
	termGrace time.Duration
	killGrace time.Duration
	// infoTimeout replaces podmanInfoTimeout when not zero.
	infoTimeout time.Duration
}

func runPodman(
	ctx context.Context,
	cfg Config,
	run PodmanRun,
	plan podmanPlan,
) (exitCode int, err error) {
	bin, err := lookPodman(cfg.Podman.Bin)
	if err != nil {
		return 0, err
	}

	if err := checkPodmanLocal(ctx, bin, cmp.Or(plan.infoTimeout, podmanInfoTimeout)); err != nil {
		return 0, err
	}

	// The session serves until podman exited, also after ctx ended, because
	// podman may still pull while it handles the interrupt.
	sess, err := StartSession(
		context.WithoutCancel(ctx),
		cfg,
		SessionOption{ReadOnly: plan.readOnly, Stderr: run.Stderr},
	)
	if err != nil {
		return 0, fmt.Errorf("podman: %w", err)
	}

	defer func() {
		if cerr := sess.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("podman: %w", cerr)
		}
	}()

	conf, cleanup, err := writeRegistriesConf(ctx, sess, plan.extraHosts)
	if err != nil {
		return 0, fmt.Errorf("podman: %w", err)
	}

	defer func() {
		if rerr := cleanup(); rerr != nil && err == nil {
			err = fmt.Errorf("podman: %w", rerr)
		}
	}()

	runs, err := plan.args(sess.Addr(), sess)
	if err != nil {
		return 0, fmt.Errorf("podman: %w", err)
	}

	// One session and one registries.conf serve every run. A run that fails
	// stops the rest, as podman stops at the first image it cannot pull.
	for i, args := range runs {
		if i > 0 && ctx.Err() != nil {
			return 0, fmt.Errorf("podman: %w", context.Cause(ctx))
		}

		exitCode, err = runPodmanOnce(ctx, bin, conf, args, run, plan)
		if err != nil || exitCode != 0 {
			return exitCode, err
		}
	}

	return 0, nil
}

// lookPodman resolves the podman executable before anything starts, so that
// a missing podman leaves no server and no file behind.
func lookPodman(bin string) (string, error) {
	if bin == "" {
		return "", errors.New(
			"podman: no podman executable: set --podman-bin, podman.bin or " +
				EnvPrefix + "PODMAN_BIN",
		)
	}

	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf(
			"podman: podman executable %q: %w: set --podman-bin, podman.bin or %sPODMAN_BIN",
			bin, err, EnvPrefix,
		)
	}

	return path, nil
}

// writeRegistriesConf writes the registries.conf for sess into a new private
// directory. cleanup removes the directory.
func writeRegistriesConf(
	ctx context.Context,
	sess *Session,
	extraHosts []string,
) (conf string, cleanup func() error, err error) {
	hosts, err := storeHosts(ctx, sess.Handler())
	if err != nil {
		return "", nil, fmt.Errorf("list the registry hosts of %s: %w", sess.store.location, err)
	}

	text, err := podmanconf.Registries(sess.Addr(), append(hosts, extraHosts...))
	if err != nil {
		return "", nil, fmt.Errorf("registries.conf for %s: %w", sess.store.location, err)
	}

	// MkdirTemp creates the directory with mode 0700.
	dir, err := os.MkdirTemp("", podmanTempPattern)
	if err != nil {
		return "", nil, fmt.Errorf("create the directory of registries.conf: %w", err)
	}

	cleanup = func() error {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove the directory of registries.conf: %w", err)
		}

		return nil
	}

	conf = filepath.Join(dir, "registries.conf")
	if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
		return "", nil, errors.Join(fmt.Errorf("write %s: %w", conf, err), cleanup())
	}

	return conf, cleanup, nil
}
