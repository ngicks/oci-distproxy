package commands

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// runCliEnv makes the test binary run the command tree with its arguments
// in place of the tests, so a test runs oci-distproxy as another process.
const runCliEnv = "OCI_DISTPROXY_TEST_RUN_CLI"

// TestMain points os.UserCacheDir at a temporary directory, so that no test
// reaches the staged store of the user through a command without a store.
func TestMain(m *testing.M) {
	if os.Getenv(runCliEnv) == "1" {
		os.Exit(runCli(os.Args[1:]))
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

// runCli runs the command tree with an interrupt ending its context. It
// leaves out the signal error that main reports in place of the error of
// the context.
func runCli(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	root := rootCmd()
	root.SetArgs(args)

	if err := root.ExecuteContext(ctx); err != nil {
		return cli.Exit(os.Stderr, err)
	}

	return 0
}
