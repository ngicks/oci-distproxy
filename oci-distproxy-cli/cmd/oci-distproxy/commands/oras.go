package commands

import (
	"github.com/spf13/cobra"
)

func orasCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "oras",
		Short: "Run oras against stores by real image refs",
		Long: `oras runs the oras CLI against stores by the real image refs. The wrapper
serves each store on a random port of 127.0.0.1. The server stops when oras
exits. oras prints the address of the server in its output. Options of oras
go after -- and pass to oras unchanged. --oras-bin (oras.bin) names the oras
executable.`,
	}

	orasCopyCmd(cmd, flagConfig)

	for _, c := range orasStoreCommands {
		orasStoreCmd(cmd, flagConfig, c)
	}

	orasManifestCmd(cmd, flagConfig)

	parent.AddCommand(cmd)
}
