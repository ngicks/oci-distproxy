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
	// store. It is os.UserCacheDir when nil.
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
// starts no server and opens nothing but the lock.
//
// The lock is exclusive, or shared with run.ReadOnly, as for any other user
// of the store directory. See lockStoreDir. A cfg without a store location
// holds the staged store of StagedStoreDir. StoreHold creates a missing
// directory unless run.ReadOnly is set. A tar, url, s3 or ssh store is
// refused.
// The end of ctx during the wait for the lock returns an error that wraps
// the cause of ctx.
func StoreHold(ctx context.Context, cfg Config, run StoreHoldRun) (err error) {
	dir, staged, err := storeHoldDir(cfg.Store, run)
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

	release, err := lockStoreDir(ctx, dir, !run.ReadOnly, run.Stderr)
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

	if err := waitStdinEof(ctx, run.Stdin); err != nil {
		return fmt.Errorf("store hold: read stdin: %w", err)
	}

	return nil
}

// storeHoldDir returns the absolute store directory of c, or of the staged
// store when c locates no store, and reports whether it is the staged store.
func storeHoldDir(c StoreConfig, run StoreHoldRun) (dir string, staged bool, err error) {
	c, staged, err = c.withStagedStore(run.UserCacheDir)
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

// waitStdinEof returns when stdin reaches EOF or ctx ends. A nil stdin waits
// for ctx. A read error other than EOF is returned.
//
// No read of stdin can be cancelled. The goroutine that reads it is left
// behind when ctx ends first, and the process exits soon after. An errgroup
// would wait for that goroutine.
func waitStdinEof(ctx context.Context, stdin io.Reader) error {
	if stdin == nil {
		<-ctx.Done()
		return nil
	}

	done := make(chan error, 1)

	go func() {
		_, err := io.Copy(io.Discard, stdin)
		done <- err
	}()

	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	}
}
