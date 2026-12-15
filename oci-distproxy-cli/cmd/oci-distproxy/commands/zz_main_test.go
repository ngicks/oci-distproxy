package commands

import (
	"fmt"
	"os"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// runCliEnv makes the test binary run the command tree with its arguments
// in place of the tests, so a test runs oci-distproxy as another process.
const runCliEnv = "OCI_DISTPROXY_TEST_RUN_CLI"

// TestMain points os.UserCacheDir at a temporary directory through
// XDG_CACHE_HOME, so that no test reaches the staged store of the user
// through a command without a store. XDG_CACHE_HOME moves the user cache
// directory on Linux only, and os.UserCacheDir reads HOME on macOS. HOME
// stays, because the tests with the real skopeo read the policy.json of the
// user below HOME. A test that relies on the staged store therefore skips
// on other systems or passes its own user cache directory.
func TestMain(m *testing.M) {
	if os.Getenv(runCliEnv) == "1" {
		os.Exit(runCli())
	}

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

// runCli runs the command tree through Execute and cli.Main, the path of
// main, so a test sees the exit code main gives for a signal.
func runCli() int {
	return cli.Main(Execute, os.Stderr)
}
