package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// runCliEnv makes the test binary run the command tree with its arguments
// in place of the tests, so a test runs oci-distproxy as another process.
const runCliEnv = "OCI_DISTPROXY_TEST_RUN_CLI"

// TestMain points os.UserCacheDir at a temporary directory, so that no test
// reaches the staged store of the user through a command without a store. HOME
// moves too, because os.UserCacheDir reads HOME alone on macOS.
func TestMain(m *testing.M) {
	if os.Getenv(runCliEnv) == "1" {
		os.Exit(runCli())
	}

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

// runCli runs the command tree through Execute and cli.Main, the path of
// main, so a test sees the exit code main gives for a signal.
func runCli() int {
	return cli.Main(Execute, os.Stderr)
}
