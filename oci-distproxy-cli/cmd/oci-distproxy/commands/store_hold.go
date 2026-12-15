package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func storeHoldCmd(parent *cobra.Command, flagConfig *string) {
	var flagReadOnly, flagStoreFlagsOnly bool

	cmd := &cobra.Command{
		Use:   "hold",
		Short: "Hold the lock of a store directory until stdin closes",
		Long: `hold takes the lock of the store directory and prints one line of JSON to
stdout: {"version":"<version>","dir":"<absolute store directory>"}. The
version is the output of oci-distproxy version. hold then keeps the lock
until stdin reaches EOF or an interrupt arrives, and exits with 0. hold
starts no server.

hold takes the exclusive lock. --read-only takes the shared lock. A process
that waits for the lock prints one note to stderr. The EOF of stdin or an
interrupt ends the wait, and hold then exits with 125.

Without a store flag and without a store in the config file or the
environment, hold uses the staged store of oci-distproxy podman push: the
directory of staged.dir (OCI_DISTPROXY_STAGED_DIR), else oci-distproxy/store
below the user cache directory. hold creates a missing store directory
unless --read-only is set. hold takes a store directory only. A tar, url, s3
or ssh store is refused.

A failure of hold exits with 125.`,
		Example: `  oci-distproxy store hold --dir ./store
  oci-distproxy store hold --read-only`,
		Args:              storeHoldArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStoreHold(cmd, args, *flagConfig, flagReadOnly, flagStoreFlagsOnly)
		},
	}

	cmd.Flags().BoolVar(&flagReadOnly, "read-only", false, "take the shared lock")

	// An --ssh store of another node sends the flag, so that the store of
	// the config file and the environment of this node cannot replace the
	// store it names. The flag is a protocol between two oci-distproxy
	// binaries and stays out of the help.
	cmd.Flags().BoolVar(
		&flagStoreFlagsOnly, "store-flags-only", false,
		"ignore the store of the config file and the environment",
	)

	if err := cmd.Flags().MarkHidden("store-flags-only"); err != nil {
		panic(err)
	}

	registerStoreFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.SkopeoWrapperError(err)
	})

	parent.AddCommand(cmd)
}

// storeHoldArgs takes no argument. Its error is a failure of the wrapper
// like every other failure of hold.
func storeHoldArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return cli.SkopeoWrapperError(err)
	}

	return nil
}

func runStoreHold(
	cmd *cobra.Command,
	_ []string,
	flagConfig string,
	flagReadOnly, flagStoreFlagsOnly bool,
) error {
	cfg, err := storeConfig(cmd, flagConfig, flagStoreFlagsOnly)
	if err != nil {
		return cli.SkopeoWrapperError(err)
	}

	return cli.SkopeoExit(0, distproxy.StoreHold(cmd.Context(), cfg, distproxy.StoreHoldRun{
		ReadOnly: flagReadOnly,
		Stdin:    cmd.InOrStdin(),
		Stdout:   cmd.OutOrStdout(),
		Stderr:   cmd.ErrOrStderr(),
	}))
}
