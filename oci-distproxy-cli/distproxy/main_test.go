package distproxy

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain points os.UserCacheDir at a temporary directory, so that no test
// reaches the staged store of the user through a config without a store. HOME
// moves too, because os.UserCacheDir reads HOME alone on macOS.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	root, err := os.MkdirTemp("", "oci-distproxy-test-home-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	defer func() { _ = os.RemoveAll(root) }()

	for name, dir := range map[string]string{
		"HOME":           filepath.Join(root, "home"),
		"XDG_CACHE_HOME": filepath.Join(root, "cache"),
	} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		if err := os.Setenv(name, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}

	return m.Run()
}
