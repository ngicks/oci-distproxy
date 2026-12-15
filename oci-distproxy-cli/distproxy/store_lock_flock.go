//go:build linux || darwin

package distproxy

import (
	"errors"
	"os"
	"syscall"
)

// tryStoreLock takes the flock of f without blocking. It returns
// errStoreLocked when another open file description holds a conflicting
// lock.
func tryStoreLock(f *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}

	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)

		switch {
		case err == nil:
			return nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return errStoreLocked
		default:
			return err
		}
	}
}
