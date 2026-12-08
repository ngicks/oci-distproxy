package distproxy

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points os.UserCacheDir at a temporary directory, so that no test
// reaches the staged store of the user through a config without a store.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	cache, err := os.MkdirTemp("", "oci-distproxy-test-cache-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	defer func() { _ = os.RemoveAll(cache) }()

	if err := os.Setenv("XDG_CACHE_HOME", cache); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	return m.Run()
}
