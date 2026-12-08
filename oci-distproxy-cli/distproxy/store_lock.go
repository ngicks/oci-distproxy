package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// lockStoreDir takes the lock of the store directory dir and returns the
// function that releases it. The lock is shared when exclusive is false.
// Many processes hold the shared lock at once, and the exclusive lock
// excludes every other holder. The lock is flock(2) on the directory itself,
// so no lock file enters the store and an export layout stays clean.
//
// When another process holds a conflicting lock, lockStoreDir writes one
// note that names dir to stderr and waits. The end of ctx ends the wait
// with an error that wraps the cause of ctx.
//
// The lock belongs to the open file description. A second lockStoreDir on
// the same directory in the same process therefore conflicts with the
// first, unless both are shared.
func lockStoreDir(
	ctx context.Context,
	dir string,
	exclusive bool,
	stderr io.Writer,
) (release func() error, err error) {
	return takeStoreLock(dir, func(f *os.File) error {
		return waitStoreLock(ctx, f, exclusive, dir, stderr)
	})
}

// tryLockStoreDir is lockStoreDir without the wait and without the note. A
// lock that another process holds fails at once with an error that wraps
// errStoreLocked.
func tryLockStoreDir(dir string, exclusive bool) (release func() error, err error) {
	return takeStoreLock(dir, func(f *os.File) error {
		return storeLockError(dir, tryStoreLock(f, exclusive))
	})
}

// takeStoreLock opens the store directory dir, takes its lock with lock and
// returns the function that releases it.
func takeStoreLock(dir string, lock func(f *os.File) error) (release func() error, err error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("lock store directory %q: %w", dir, err)
	}

	defer func() {
		if err != nil {
			_ = f.Close()
		}
	}()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("lock store directory %q: %w", dir, err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("lock store directory %q: not a directory", dir)
	}

	if err := lock(f); err != nil {
		return nil, err
	}

	// Closing the only descriptor of the open file description releases the
	// lock.
	return f.Close, nil
}

// storeLockPoll is the interval of the attempts to take a held lock.
//
// A blocking flock sleeps in the kernel, and no context reaches it. A
// blocking flock in a goroutine would stay behind after ctx ended and could
// take the lock later with nobody to release it. Attempts without blocking
// let the end of ctx stop the wait at once.
const storeLockPoll = 50 * time.Millisecond

// errStoreLocked is the result of tryStoreLock for a lock that another open
// file description holds.
var errStoreLocked = errors.New("store directory is locked")

func waitStoreLock(
	ctx context.Context,
	f *os.File,
	exclusive bool,
	dir string,
	stderr io.Writer,
) error {
	err := tryStoreLock(f, exclusive)
	if !errors.Is(err, errStoreLocked) {
		return storeLockError(dir, err)
	}

	if stderr != nil {
		_, _ = fmt.Fprintf(stderr,
			"note: another process holds the lock of store directory %q: waiting for it\n", dir)
	}

	ticker := time.NewTicker(storeLockPoll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf(
				"wait for the lock of store directory %q: %w", dir, context.Cause(ctx),
			)
		case <-ticker.C:
		}

		err := tryStoreLock(f, exclusive)
		if !errors.Is(err, errStoreLocked) {
			return storeLockError(dir, err)
		}
	}
}

func storeLockError(dir string, err error) error {
	if err != nil {
		return fmt.Errorf("lock store directory %q: %w", dir, err)
	}

	return nil
}
