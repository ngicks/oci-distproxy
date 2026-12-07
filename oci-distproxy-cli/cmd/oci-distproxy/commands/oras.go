package commands

import (
	"github.com/spf13/cobra"
)

func orasCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "oras",
		Short: "Run oras against stores by real image refs",
		Long: `oras runs the oras CLI with a server for each store, so oras reads and
writes a store by the real image refs. The server listens on a random port of
127.0.0.1 and stops when oras exits. oras prints the address of the server
in its output.`,
	}

	orasCopyCmd(cmd, flagConfig)

	for _, c := range orasStoreCommands {
		orasStoreCmd(cmd, flagConfig, c)
	}

	orasManifestCmd(cmd, flagConfig)

	parent.AddCommand(cmd)
}
