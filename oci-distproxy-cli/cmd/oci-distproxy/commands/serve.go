package commands

import (
	"errors"

	"github.com/spf13/cobra"
)

func serveCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve a store as an OCI registry on its own",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return errors.New("serve: not implemented")
		},
	}

	parent.AddCommand(cmd)
}
