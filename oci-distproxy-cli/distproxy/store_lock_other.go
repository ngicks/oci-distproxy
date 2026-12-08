//go:build !linux && !darwin

package distproxy

import (
	"os"
)

// tryStoreLock takes no lock. The lock of a store directory exists on Linux
// and macOS only, and the binary still builds for other systems.
func tryStoreLock(*os.File, bool) error {
	return nil
}
