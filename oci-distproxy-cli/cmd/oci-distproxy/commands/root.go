// Package commands wires the oci-distproxy command tree.
package commands

import (
	"context"

	"github.com/spf13/cobra"
)

func Execute(ctx context.Context) error {
	return rootCmd().ExecuteContext(ctx)
}

func rootCmd() *cobra.Command {
	var flagConfig string

	cmd := &cobra.Command{
		Use:   "oci-distproxy",
		Short: "Serve a store as an OCI registry",
		// main prints the returned error once; cobra would print it again
		// together with the usage text.
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	cmd.PersistentFlags().StringVar(&flagConfig, "config", "", "path to the config file")

	configCmd(cmd, &flagConfig)
	serveCmd(cmd, &flagConfig)

	return cmd
}
