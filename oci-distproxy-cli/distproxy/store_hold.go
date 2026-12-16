package distproxy

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// StoreHoldRun is one run of StoreHold.
type StoreHoldRun struct {
	// ReadOnly takes the shared lock in place of the exclusive one. A missing
	// directory is then an error.
	ReadOnly bool
	// Stdin ends the hold when it reaches EOF. A nil Stdin holds until ctx
	// ends.
	Stdin io.Reader
	// Stdout receives the StoreHoldLine and nothing else.
	Stdout io.Writer
	// Stderr receives the note about a wait for the lock. Nil discards it.
	Stderr io.Writer
	// UserCacheDir returns the user cache directory, which holds the staged
	// store when staged.dir is empty. It is os.UserCacheDir when nil.
	UserCacheDir func() (string, error)
}

// StoreHoldLine is the line StoreHold writes to its stdout once it holds
// the lock.
type StoreHoldLine struct {
	// Version is the version of the binary, as Version returns it.
	Version string `json:"version"`
	// Dir is the absolute path of the store directory.
	Dir string `json:"dir"`
}

// StoreHold takes the lock of the store directory of cfg, writes one
// StoreHoldLine as JSON and a newline to run.Stdout, and holds the lock
// until run.Stdin reaches EOF or ctx ends. Either end returns nil. It
// starts no server and opens nothing but the lock. The EOF of run.Stdin also
// ends the wait for the lock, so a hold whose caller went away never takes
// the lock.
//
// The lock is exclusive, or shared with run.ReadOnly, as for any other user
// of the store directory. See lockStoreDir. A cfg without a store location
// holds the staged store of StagedStoreDir. StoreHold creates a missing
// directory unless run.ReadOnly is set. A tar, url, s3 or ssh store is
// refused.
// The end of ctx or the EOF of run.Stdin during the wait for the lock
// returns an error that wraps the cause.
func StoreHold(ctx context.Context, cfg Config, run StoreHoldRun) (err error) {
	dir, staged, err := storeHoldDir(cfg.Store, cfg.Staged.Dir, run)
	if err != nil {
		return fmt.Errorf("store hold: %w", err)
	}

	switch {
	case run.ReadOnly:
	case staged:
		if err := createStagedStore(dir); err != nil {
			return fmt.Errorf("store hold: %w", err)
		}
	default:
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("store hold: create store directory %q: %w", dir, err)
		}
	}

	held, stop := watchStdin(ctx, run.Stdin)
	defer stop()

	release, err := lockStoreDir(held, dir, !run.ReadOnly, run.Stderr)
	if err != nil {
		return fmt.Errorf("store hold: %w", err)
	}

	defer func() {
		if rerr := release(); rerr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("store hold: release store directory %q: %w", dir, rerr),
			)
		}
	}()

	// Package cli imports this package, so the line is written here to avoid
	// an import cycle.
	line, err := json.Marshal(StoreHoldLine{Version: Version(), Dir: dir})
	if err != nil {
		return fmt.Errorf("store hold: %w", err)
	}

	if _, err := run.Stdout.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("store hold: write stdout: %w", err)
	}

	<-held.Done()

	if cause := context.Cause(held); ctx.Err() == nil && !errors.Is(cause, errStdinEof) {
		return fmt.Errorf("store hold: %w", cause)
	}

	return nil
}

// storeHoldDir returns the absolute store directory of c, or of the staged
// store in stagedDir when c locates no store, and reports whether it is the
// staged store.
func storeHoldDir(
	c StoreConfig,
	stagedDir string,
	run StoreHoldRun,
) (dir string, staged bool, err error) {
	c, staged, err = c.withStagedStore(stagedDir, run.UserCacheDir)
	if err != nil {
		return "", false, err
	}

	if _, err := c.validate(""); err != nil {
		return "", false, err
	}

	var other []string

	for _, o := range []struct {
		flag string
		set  bool
	}{
		{"--tar", c.Tar != ""},
		{"--url", c.Url != ""},
		{"--s3-bucket", c.S3.Bucket != ""},
		{"--ssh", c.Ssh != ""},
	} {
		if o.set {
			other = append(other, o.flag)
		}
	}

	if len(other) > 0 {
		return "", false, fmt.Errorf(
			"%s is set: store hold takes a store directory with --dir",
			strings.Join(other, " and "),
		)
	}

	dir, err = filepath.Abs(c.Dir)
	if err != nil {
		return "", false, fmt.Errorf("store directory %q: %w", c.Dir, err)
	}

	return dir, staged, nil
}

// errStdinEof is the cause of the context of watchStdin when stdin reaches
// EOF.
var errStdinEof = errors.New("stdin reached EOF")

// watchStdin returns a context that ends with ctx, or with the cause
// errStdinEof when stdin reaches EOF. A read error of stdin ends it with that
// error. A nil stdin is never read. stop ends the context and must be
// called.
//
// The far commands of an --ssh store get no signal when the connection
// ends, and the EOF of stdin is the only end they see.
//
// No read of stdin can be cancelled. The goroutine that reads it is left
// behind when the context ends first, and the process exits soon after. An
// errgroup would wait for that goroutine, so the goroutine only cancels.
func watchStdin(ctx context.Context, stdin io.Reader) (_ context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)

	if stdin != nil {
		go func() {
			_, err := io.Copy(io.Discard, stdin)
			if err != nil {
				cancel(fmt.Errorf("read stdin: %w", err))
				return
			}

			cancel(errStdinEof)
		}()
	}

	return ctx, func() { cancel(nil) }
}
