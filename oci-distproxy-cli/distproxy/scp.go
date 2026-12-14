package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// ScpRun is one run of ScpPull or ScpPush.
type ScpRun struct {
	// Host is the far node as ssh takes it, such as a Host of the ssh
	// configuration of the user or user@host.
	Host string
	// Refs are the images to copy, each by full name with an optional tag.
	Refs []string
	// Args are options of the podman of this node: of podman pull for
	// ScpPull and of podman push for ScpPush. The far podman gets none.
	Args []string
	// Stdout and Stderr are the standard streams of the local podman and of
	// the far oci-distproxy, as in PodmanRun.
	Stdout io.Writer
	Stderr io.Writer
}

// ScpPull copies run.Refs from the podman storage of the far node run.Host
// into the podman storage of this node, and returns the exit code of the
// podman that failed.
//
// For each ref, the far oci-distproxy cfg.Scp.RemoteBin runs podman push of
// the ref into its staged store through ssh. PodmanPull then pulls every ref
// from that staged store as the store --ssh run.Host. Each far command takes
// the lock of the far store by itself and releases it when it ends.
//
// ScpPull prints one note to run.Stderr before the local pull when podman
// info of this node names a storage driver other than overlay. podman then
// pulls whole layers in place of the missing parts of zstd:chunked layers.
//
// A far command that exits with a status other than 0 ends the run with
// that status. The status of the far oci-distproxy is the status of its
// podman, or 125 for a failure of the far wrapper. The error reports a
// failure of the wrapper: a bad host or ref, a missing ssh or podman, a far
// node without the oci-distproxy executable, a failure of ssh itself, an
// error of PodmanPull and the end of ctx while a far command runs.
func ScpPull(ctx context.Context, cfg Config, run ScpRun) (exitCode int, err error) {
	const name = "scp pull"

	far, err := checkScp(cfg, run)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	// The local pull would fail only after every far push.
	podmanBin, err := lookPodman(cfg.Podman.Bin)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	for _, ref := range run.Refs {
		if code, err := far.run(ctx, run, "podman", "push", ref); err != nil || code != 0 {
			return code, wrapScpError(name, err)
		}
	}

	if ctx.Err() != nil {
		return 0, fmt.Errorf("%s: %w", name, context.Cause(ctx))
	}

	noteWholeLayers(ctx, podmanBin, run.Stderr)

	return PodmanPull(ctx, cfg.withScpStore(run.Host), PodmanPullRun{
		Refs:   run.Refs,
		Args:   run.Args,
		Stdout: run.Stdout,
		Stderr: run.Stderr,
	})
}

// ScpPush copies run.Refs from the podman storage of this node into the
// podman storage of the far node run.Host, and returns the exit code of the
// podman that failed.
//
// PodmanPush pushes each ref into the staged store of the far node as the
// store --ssh run.Host. The far oci-distproxy cfg.Scp.RemoteBin then runs
// podman pull of every ref from its staged store through ssh. Exit code and
// error follow ScpPull.
func ScpPush(ctx context.Context, cfg Config, run ScpRun) (exitCode int, err error) {
	const name = "scp push"

	far, err := checkScp(cfg, run)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	pushCfg := cfg.withScpStore(run.Host)

	for _, ref := range run.Refs {
		if ctx.Err() != nil {
			return 0, fmt.Errorf("%s: %w", name, context.Cause(ctx))
		}

		code, err := PodmanPush(ctx, pushCfg, PodmanPushRun{
			Image:  ref,
			Args:   run.Args,
			Stdout: run.Stdout,
			Stderr: run.Stderr,
		})
		if err != nil || code != 0 {
			return code, wrapScpError(name, err)
		}
	}

	code, err := far.run(ctx, run, slices.Concat([]string{"podman", "pull"}, run.Refs)...)

	return code, wrapScpError(name, err)
}

// scpFar runs commands of the far oci-distproxy through ssh.
type scpFar struct {
	sshBin string
	host   string
	farBin string
}

// checkScp refuses a run that cannot work before any ssh starts, and returns
// the far side of the run.
func checkScp(cfg Config, run ScpRun) (scpFar, error) {
	switch {
	case run.Host == "":
		return scpFar{}, errors.New("no host: give the far node as ssh takes it")
	case strings.HasPrefix(run.Host, "-"):
		return scpFar{}, fmt.Errorf(
			"host %q starts with -, which ssh would read as an option", run.Host,
		)
	case strings.Contains(run.Host, ":"):
		// The store --ssh reads <host>:<dir>, and scp always uses the staged
		// store of the far node.
		return scpFar{}, fmt.Errorf(
			"host %q holds a colon: give the host alone; scp uses the staged store of the far node",
			run.Host,
		)
	case len(run.Refs) == 0:
		return scpFar{}, errors.New("no image ref: give image refs by full name")
	}

	// The far oci-distproxy would read a ref that starts with - as one of its
	// options. The far wrapper checks every other property of a ref itself,
	// so a ref reaches it as the user wrote it.
	for _, ref := range run.Refs {
		if strings.HasPrefix(ref, "-") {
			return scpFar{}, fmt.Errorf("image ref %q starts with -", ref)
		}
	}

	remote := sshRemote{bin: cfg.Ssh.Bin, farBin: cfg.Scp.RemoteBin}

	sshBin, err := remote.look()
	if err != nil {
		return scpFar{}, err
	}

	return scpFar{sshBin: sshBin, host: run.Host, farBin: remote.farBin}, nil
}

// withScpStore returns c with the staged store of the far node host as its
// only store, so that no store of the config file or the environment mixes
// in.
func (c Config) withScpStore(host string) Config {
	c.Store = StoreConfig{Ssh: host, Layout: string(exportlayout.Registry)}

	return c
}

// run runs the far oci-distproxy with args and returns its exit status. The
// streams of the far command are the streams of run, and stdin is empty.
func (f scpFar) run(ctx context.Context, run ScpRun, args ...string) (int, error) {
	name := fmt.Sprintf("%s on %s", strings.Join(args[:2], " "), f.host)

	if ctx.Err() != nil {
		return 0, fmt.Errorf("%s: %w", name, context.Cause(ctx))
	}

	end, err := runChildEnd(ctx, childProcess{
		name:   name,
		bin:    f.sshBin,
		args:   []string{f.host, shellQuote(slices.Concat([]string{f.farBin}, args))},
		stdout: run.Stdout,
		stderr: run.Stderr,
		// ssh passes no signal to the far command. The end of ssh closes the
		// connection, which is the only interrupt the far node gets.
		termGrace: 0,
		killGrace: sshStopGrace,
	})

	// A signal of the terminal reaches ssh as well, and ssh may end before
	// ctx does.
	if ctx.Err() != nil {
		return 0, fmt.Errorf("%s: %w", name, context.Cause(ctx))
	}

	switch {
	case err != nil:
		return 0, err
	case isFarBinMissing(end):
		return 0, farBinMissingError(name, f.host, f.farBin, end)
	case end.signal != 0:
		return 0, fmt.Errorf("%s: ssh ended by signal %v", name, end.signal)
	case end.code == 255:
		return 0, fmt.Errorf("%s: ssh failed with exit status 255", name)
	}

	return end.code, nil
}

// wrapScpError prefixes a not nil err with name.
func wrapScpError(name string, err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("%s: %w", name, err)
}

// noteWholeLayers writes one note to stderr when podman info of bin names a
// storage driver other than overlay. podman info shows no pull option, so
// an overlay node without enable_partial_images gets no note. A podman info
// that fails writes nothing, because the pull reports its own failure.
func noteWholeLayers(ctx context.Context, bin string, stderr io.Writer) {
	if stderr == nil {
		return
	}

	infoCtx, cancel := context.WithTimeout(ctx, podmanInfoTimeout)
	defer cancel()

	stdout := &tailBuffer{limit: podmanInfoOutputLimit}

	cmd := exec.CommandContext(infoCtx, bin, "info", "--format", "{{.Store.GraphDriverName}}")
	cmd.Stdout = stdout
	cmd.WaitDelay = childWaitDelay

	if cmd.Run() != nil {
		return
	}

	driver := strings.TrimSpace(stdout.String())
	if driver == "" || driver == "overlay" {
		return
	}

	_, _ = fmt.Fprintf(stderr,
		"note: podman of this node uses the storage driver %q and pulls whole layers: "+
			"a partial pull needs the driver overlay and enable_partial_images = \"true\" "+
			"in the pull_options of storage.conf\n",
		driver,
	)
}
