package distproxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
	// Verify makes podman pull check the signatures of the pulled images.
	// podman then requires a signature of a key of gpg.verify.key_file.
	//
	// The field has no generated flag. The generated flags of this section
	// are defined on every podman command. The flag --verify belongs to
	// podman pull alone.
	Verify bool `json:"verify" yaml:"verify" env:"VERIFY"`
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
// It gives podman no signature policy. It writes a warning line to
// run.Stderr when cfg.Podman.Verify is set.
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

	// A pull through RunPodman gets no policy, so a configured verify would
	// otherwise pass unnoticed.
	if cfg.Podman.Verify && run.Stderr != nil {
		_, _ = fmt.Fprintln(run.Stderr, podmanVerifyIgnored)
	}

	return runPodman(ctx, cfg, run, podmanPlan{
		readOnly: run.ReadOnly,
		args: func(string, podmanFiles, *Session) ([][]string, error) {
			return [][]string{run.Args}, nil
		},
	})
}

// podmanVerifyIgnored is the warning of RunPodman about podman.verify.
const podmanVerifyIgnored = "warning: oci-distproxy podman -- ignores podman.verify " +
	"and checks no signature. Use oci-distproxy podman pull for a verified pull."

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
)

// podmanPlan is what a podman run through runPodman varies.
type podmanPlan struct {
	// readOnly rejects every write to the store.
	readOnly bool
	// extraHosts are registry hosts to send to the session beside the hosts
	// of the store, such as the hosts of image refs that the run writes.
	extraHosts []string
	// args returns the arguments of each podman run, in the order they run.
	// It runs once the session serves and the files are written, so
	// arguments can name addr and files and come from the store. No
	// arguments run no podman.
	args func(addr string, files podmanFiles, sess *Session) ([][]string, error)
	// termGrace and killGrace replace podmanTermGrace and podmanKillGrace
	// when not zero.
	termGrace time.Duration
	killGrace time.Duration
	// infoTimeout replaces podmanInfoTimeout when not zero.
	infoTimeout time.Duration
	// policy, when not nil, returns the content of a policy.json, or the
	// refusal of the run. It runs after the remote check and before the
	// session starts. podman gets the file through CONTAINERS_POLICY_JSON,
	// and args names it with --signature-policy. The session then serves the
	// signatures extension, which a signedBy requirement of the policy reads.
	policy func() ([]byte, error)
	// prepare, when not nil, runs once the checks of podman and the policy
	// passed and before the session starts. It may create what the session
	// opens.
	prepare func() error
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

	var policy []byte
	if plan.policy != nil {
		if policy, err = plan.policy(); err != nil {
			return 0, err
		}
	}

	if plan.prepare != nil {
		if err := plan.prepare(); err != nil {
			return 0, err
		}
	}

	// The session serves until podman exited, also after ctx ended, because
	// podman may still pull while it handles the interrupt. StartSession
	// still gets ctx, so that an interrupt ends a wait for the lock of the
	// store directory.
	sess, err := StartSession(
		ctx,
		cfg,
		SessionOption{
			ReadOnly: plan.readOnly, Signatures: policy != nil, Stderr: run.Stderr, detached: true,
		},
	)
	if err != nil {
		return 0, fmt.Errorf("podman: %w", err)
	}

	defer func() {
		if cerr := sess.closeAfter(ctx); cerr != nil && err == nil {
			err = fmt.Errorf("podman: %w", cerr)
		}
	}()

	files, cleanup, err := writePodmanFiles(ctx, sess, plan.extraHosts, policy)
	if err != nil {
		return 0, fmt.Errorf("podman: %w", err)
	}

	defer func() {
		if rerr := cleanup(); rerr != nil && err == nil {
			err = fmt.Errorf("podman: %w", rerr)
		}
	}()

	runs, err := plan.args(sess.Addr(), files, sess)
	if err != nil {
		return 0, fmt.Errorf("podman: %w", err)
	}

	// One session and one registries.conf serve every run. A run that fails
	// stops the rest, as podman stops at the first image it cannot pull.
	for i, args := range runs {
		if i > 0 && ctx.Err() != nil {
			return 0, fmt.Errorf("podman: %w", context.Cause(ctx))
		}

		exitCode, err = runPodmanOnce(ctx, bin, files, args, run, plan)
		if err != nil || exitCode != 0 {
			return exitCode, err
		}
	}

	return 0, nil
}

// lookPodman resolves the podman executable before anything starts, so that
// a missing podman leaves no server and no file behind.
func lookPodman(bin string) (string, error) {
	return lookBin("podman", bin, "--podman-bin, podman.bin or "+EnvPrefix+"PODMAN_BIN")
}

// podmanFiles are the files that a podman run reads, in the private
// directory of the run.
type podmanFiles struct {
	// registriesConf is the registries.conf for the session.
	registriesConf string
	// policy is the policy.json, or "" when podman keeps its own policy.
	policy string
}

// writePodmanFiles writes the registries.conf for sess, and policy as
// policy.json when policy is not nil, into a new private directory. cleanup
// removes the directory.
func writePodmanFiles(
	ctx context.Context,
	sess *Session,
	extraHosts []string,
	policy []byte,
) (files podmanFiles, cleanup func() error, err error) {
	hosts, err := storeHosts(ctx, sess.Handler())
	if err != nil {
		return podmanFiles{}, nil, fmt.Errorf(
			"list the registry hosts of %s: %w", sess.store.location, err,
		)
	}

	text, err := podmanconf.Registries(sess.Addr(), append(hosts, extraHosts...))
	if err != nil {
		return podmanFiles{}, nil, fmt.Errorf(
			"registries.conf for %s: %w", sess.store.location, err,
		)
	}

	// MkdirTemp creates the directory with mode 0700.
	dir, err := os.MkdirTemp("", podmanTempPattern)
	if err != nil {
		return podmanFiles{}, nil, fmt.Errorf("create the directory of the podman files: %w", err)
	}

	cleanup = func() error {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove the directory of the podman files: %w", err)
		}

		return nil
	}

	files.registriesConf = filepath.Join(dir, "registries.conf")
	if err := os.WriteFile(files.registriesConf, []byte(text), 0o600); err != nil {
		return podmanFiles{}, nil, errors.Join(
			fmt.Errorf("write %s: %w", files.registriesConf, err), cleanup(),
		)
	}

	if policy != nil {
		files.policy = filepath.Join(dir, "policy.json")
		if err := os.WriteFile(files.policy, policy, 0o600); err != nil {
			return podmanFiles{}, nil, errors.Join(
				fmt.Errorf("write %s: %w", files.policy, err), cleanup(),
			)
		}
	}

	return files, cleanup, nil
}
