package commands

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func scpCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "scp",
		Short: "Copy podman images between this node and another node over ssh",
		Long: `scp copies images between the podman storage of this node and the podman
storage of another node. The ssh command of this node carries every
connection, and every setting of the ssh configuration of the user applies.
The far node needs oci-distproxy and podman. The images travel through the
staged store of the far node, the store of oci-distproxy podman push and
podman pull without a store flag. This node uses no staged store of its own.

--ssh-bin (ssh.bin) names the ssh executable, and --remote-bin
(scp.remote_bin) the oci-distproxy executable of the far node. The far
oci-distproxy reads its own config file and environment, except the store
settings: it always uses its staged store, which its staged.dir locates.
The far oci-distproxy must know scp, or scp fails with 125. An interrupt or
a lost connection ends the far podman.`,
	}

	scpPullCmd(cmd, flagConfig)
	scpPushCmd(cmd, flagConfig)
	scpFarCmd(cmd, flagConfig)

	parent.AddCommand(cmd)
}

// registerScpFlags defines the ssh, scp and podman flags of an scp command,
// and makes a flag error a failure of the wrapper. scp takes no store flag,
// because it always uses the staged store of the far node.
func registerScpFlags(cmd *cobra.Command) {
	registerSshFlags(cmd.Flags())
	(&distproxy.PodmanConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.PodmanWrapperError(err)
	})
}

// scpArgs takes the host and at least one ref before --.
func scpArgs(cmd *cobra.Command, args []string) error {
	if operands, _ := splitAtDash(cmd, args); len(operands) < 2 {
		return cli.PodmanWrapperError(errors.New(
			"give the host and at least one image ref: " + cmd.CommandPath() + " <host> <ref>...",
		))
	}

	return nil
}

// runScp runs scp, ScpPull or ScpPush, with the host, the refs and the
// podman options of args.
func runScp(
	cmd *cobra.Command,
	args []string,
	flagConfig string,
	scp func(context.Context, distproxy.Config, distproxy.ScpRun) (int, error),
) error {
	cfg, err := podmanConfig(cmd, flagConfig)
	if err != nil {
		return cli.PodmanWrapperError(err)
	}

	operands, options := splitAtDash(cmd, args)

	return cli.PodmanExit(scp(cmd.Context(), cfg, distproxy.ScpRun{
		Host:   operands[0],
		Refs:   operands[1:],
		Args:   options,
		Stdout: cmd.OutOrStdout(),
		Stderr: cmd.ErrOrStderr(),
	}))
}
