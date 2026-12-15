package distproxy

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"time"
)

// ScpFarRun is one run of ScpFarPush or ScpFarPull on the far node of scp.
type ScpFarRun struct {
	// Refs are the images to copy, each by full name with an optional tag.
	Refs []string
	// Stdin ends the run when it reaches EOF. The ssh of the other node
	// holds it open while the other node waits for the run.
	Stdin io.Reader
	// Stdout receives one ScpFarLine and then the output of podman.
	Stdout io.Writer
	// Stderr is the standard error of podman.
	Stderr io.Writer
	// UserCacheDir returns the user cache directory, which holds the staged
	// store when staged.dir is empty. It is os.UserCacheDir when nil.
	UserCacheDir func() (string, error)
}

// ScpFarLine is the line that ScpFarPush and ScpFarPull write to stdout
// before anything else. The other node reads it to tell a far oci-distproxy
// that runs the command from one that does not know it.
type ScpFarLine struct {
	// Version is the version of the binary, as Version returns it.
	Version string `json:"version"`
}

// ScpFarPush is the far side of ScpPull. It pushes each of run.Refs from the
// podman storage of this node into the staged store of this node, as
// PodmanPush does, and returns the exit code of the podman that failed.
//
// The staged store is the store whatever cfg.Store says, because the other
// node reads the staged store. cfg.Staged locates it. The other settings of
// cfg apply.
//
// The EOF of run.Stdin ends the run as the end of ctx does. podman then gets
// SIGTERM at once.
func ScpFarPush(ctx context.Context, cfg Config, run ScpFarRun) (exitCode int, err error) {
	return runScpFar(ctx, cfg, run, "scp far push",
		func(ctx context.Context, cfg Config) (int, error) {
			for _, ref := range run.Refs {
				code, err := podmanPush(ctx, cfg, PodmanPushRun{
					Image:        ref,
					Stdout:       run.Stdout,
					Stderr:       run.Stderr,
					UserCacheDir: run.UserCacheDir,
				}, farPodmanTermGrace)
				if err != nil || code != 0 {
					return code, err
				}
			}

			return 0, nil
		},
	)
}

// ScpFarPull is the far side of ScpPush. It pulls run.Refs from the staged
// store of this node into the podman storage of this node, as PodmanPull
// does. Store, stdin and exit code follow ScpFarPush.
func ScpFarPull(ctx context.Context, cfg Config, run ScpFarRun) (exitCode int, err error) {
	return runScpFar(ctx, cfg, run, "scp far pull",
		func(ctx context.Context, cfg Config) (int, error) {
			return podmanPull(ctx, cfg, PodmanPullRun{
				Refs:         run.Refs,
				Stdout:       run.Stdout,
				Stderr:       run.Stderr,
				UserCacheDir: run.UserCacheDir,
			}, defaultPullBatchLimit, farPodmanTermGrace)
		},
	)
}

// farPodmanTermGrace is the wait for podman of the far node after the run
// ended. No terminal reaches podman there, so the end of the connection is
// the only interrupt, and podman gets SIGTERM at once. A grace of 0 would
// select podmanTermGrace.
const farPodmanTermGrace = time.Millisecond

// runScpFar writes the ScpFarLine and runs work with the staged store and a
// context that the EOF of run.Stdin ends.
func runScpFar(
	ctx context.Context,
	cfg Config,
	run ScpFarRun,
	name string,
	work func(context.Context, Config) (int, error),
) (int, error) {
	line, err := json.Marshal(ScpFarLine{Version: Version()})
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	if _, err := run.Stdout.Write(append(line, '\n')); err != nil {
		return 0, fmt.Errorf("%s: write stdout: %w", name, err)
	}

	if len(run.Refs) == 0 {
		return 0, fmt.Errorf("%s: no image ref", name)
	}

	cfg.Store = DefaultConfig().Store

	connected, stop := watchStdin(ctx, run.Stdin)
	defer stop()

	code, err := work(connected, cfg)

	if cause := context.Cause(connected); ctx.Err() == nil && errors.Is(cause, errStdinEof) {
		return code, fmt.Errorf("%s: the other node went away: %w", name, cause)
	}

	if err != nil {
		return code, fmt.Errorf("%s: %w", name, err)
	}

	return code, nil
}
