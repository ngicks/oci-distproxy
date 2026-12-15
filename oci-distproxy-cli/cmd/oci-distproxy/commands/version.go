package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func versionCmd(parent *cobra.Command) {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version of oci-distproxy",
		Long: `version prints the module version of the binary. A binary built in a
checkout prints the vcs revision, with +dirty for a modified tree.`,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE:              runVersion,
	}

	parent.AddCommand(cmd)
}

func runVersion(cmd *cobra.Command, _ []string) error {
	return cli.RenderVersion(cmd.OutOrStdout(), distproxy.Version())
}
