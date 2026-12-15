package distproxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// OrasRun is one run of a single-store oras command through OrasRunCommand.
type OrasRun struct {
	// Command names the oras command by its words, such as {"discover"} or
	// {"manifest", "fetch"}. The commands are discover, resolve, pull,
	// manifest fetch, attach, push, tag and manifest push.
	Command []string
	// Args are the image ref by its full name and the operands of the
	// command after it: the files of attach, push and manifest push and the
	// new tags of tag. An operand that starts with - stays an operand.
	Args []string
	// Options are options of oras. They pass to oras unchanged.
	Options []string
	// Stdin, Stdout and Stderr are the standard streams of oras. An
	// *os.File passes to oras as it is, so a terminal stays a terminal.
	// Stderr also receives the warnings of the wrapper and of the server
	// while oras writes to it, so a Stderr that is no *os.File must be safe
	// for concurrent use.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// OrasRunCommand runs one oras command against the store of cfg and returns
// the exit code of oras.
//
// It serves the store with a Session on a random port of 127.0.0.1 and
// runs cfg.Oras.Bin in the working directory of this process, so file
// operands name the same files for oras as for the caller. The image ref
// names the image by its full name, such as docker.io/library/ubuntu:24.04.
// oras gets <session address>/<repository in the store> in its place, with
// the tag or digest of the ref. A registry host with a port is held under
// its alias, as hostalias.Alias names it. The tag list of push and manifest
// push, such as :v1,v2, passes unchanged. The operands pass unchanged.
//
// oras gets run.Options first and then --plain-http, because the session
// serves plain http. discover, attach and manifest push also get
// --distribution-spec v1.1-referrers-api, because a store keeps its
// referrers behind the referrers API and holds no referrers tag. oras takes
// the last value of a repeated option, so these win over a contrary option
// of run.Options. The ref and the operands follow a --, so oras reads none
// of them as an option. OrasRunCommand does not read run.Options: an
// option of a newer oras passes, and so does an option that points oras
// away from the session, such as --oci-layout or --resolve.
//
// discover, resolve, pull and manifest fetch serve the store read-only.
// attach, push, tag and manifest push need a store that takes writes, and a
// read-only store refuses them before oras starts.
//
// When ctx ends while oras runs, OrasRunCommand keeps serving and waits for
// oras: the interrupt of a terminal reaches oras as well. oras gets SIGTERM
// if it still runs orasTermGrace later, and SIGKILL orasKillGrace after
// that.
//
// An oras that exits returns its exit code, or 128 plus the signal number
// when a signal ended it, with a nil error. The error reports a failure of
// the wrapper, such as a missing ref, an oras executable that is not found
// or a store that does not open. A refused command starts nothing.
func OrasRunCommand(ctx context.Context, cfg Config, run OrasRun) (exitCode int, err error) {
	return orasRunCommand(ctx, cfg, run, orasPlan{})
}

const (
	// orasTermGrace gives oras time to finish after an interrupt that also
	// reached oras, as Ctrl-C in a terminal does.
	orasTermGrace = 10 * time.Second
	// orasKillGrace gives oras time to stop after SIGTERM before SIGKILL
	// ends it.
	orasKillGrace = 10 * time.Second
)

// orasPlan is what tests vary of an oras run.
type orasPlan struct {
	// termGrace and killGrace replace orasTermGrace and orasKillGrace when
	// not zero.
	termGrace time.Duration
	killGrace time.Duration
}

// child returns the oras run of bin with everything but its arguments.
func (p orasPlan) child(bin string, stdin io.Reader, stdout, stderr io.Writer) childProcess {
	return childProcess{
		name:      "oras",
		bin:       bin,
		stdin:     stdin,
		stdout:    stdout,
		stderr:    stderr,
		termGrace: cmp.Or(p.termGrace, orasTermGrace),
		killGrace: cmp.Or(p.killGrace, orasKillGrace),
	}
}

func orasRunCommand(
	ctx context.Context,
	cfg Config,
	run OrasRun,
	plan orasPlan,
) (exitCode int, err error) {
	name := strings.Join(append([]string{"oras"}, run.Command...), " ")

	r, err := checkOrasRunCommand(cfg, run)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	bin, err := lookOras(cfg.Oras.Bin)
	if err != nil {
		return 0, err
	}

	if ctx.Err() != nil {
		return 0, fmt.Errorf("%s: %w", name, context.Cause(ctx))
	}

	// The session serves until oras exited, also after ctx ended, because
	// oras may still write while it handles the interrupt. StartSession
	// still gets ctx, so that an interrupt ends a wait for the lock of the
	// store directory.
	sess, err := StartSession(
		ctx, cfg,
		SessionOption{ReadOnly: !r.command.write, Stderr: run.Stderr, detached: true},
	)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	defer func() {
		if cerr := sess.closeAfter(ctx); cerr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", name, cerr))
		}
	}()

	child := plan.child(bin, run.Stdin, run.Stdout, run.Stderr)
	child.args = r.orasArgs(sess.Addr())

	return runChild(ctx, child)
}

// checkOrasRunCommand refuses a run that cannot start: a store the config
// does not describe, a missing or malformed ref, and a write to a store that
// takes none.
func checkOrasRunCommand(cfg Config, run OrasRun) (orasStoreRun, error) {
	if _, err := cfg.Store.validate(""); err != nil {
		return orasStoreRun{}, err
	}

	r, err := checkOrasStoreRun(run.Command, run.Args, run.Options)
	if err != nil {
		return orasStoreRun{}, err
	}

	if !r.command.write {
		return r, nil
	}

	need := "oras " + strings.Join(run.Command, " ") + " needs a store that takes writes"

	if cfg.Serve.ReadOnly {
		return orasStoreRun{}, errors.New("serve.read_only is set: " + need)
	}

	if err := cfg.Store.checkWritable("", need, "write to it"); err != nil {
		return orasStoreRun{}, err
	}

	return r, nil
}

// lookOras resolves the oras executable before anything starts, so that a
// missing oras leaves no server behind.
func lookOras(bin string) (string, error) {
	return lookBin("oras", bin, "--oras-bin, oras.bin or "+EnvPrefix+"ORAS_BIN")
}
