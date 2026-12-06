package commands

import (
	"github.com/spf13/cobra"
)

func skopeoCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "skopeo",
		Short: "Run skopeo between stores and registries",
		Long: `skopeo runs skopeo with a server for each store side, so images move
from or to a store without a staged oci directory or containers-storage.`,
	}

	skopeoCopyCmd(cmd, flagConfig)

	parent.AddCommand(cmd)
}
