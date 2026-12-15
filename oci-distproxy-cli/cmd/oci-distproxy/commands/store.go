package commands

import (
	"github.com/spf13/cobra"
)

func storeCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "store",
		Short: "Work on a store directory",
		Long: `store works on a store directory without serving it. Every process that
uses a store directory holds its lock: a shared lock to read and an
exclusive lock to write.`,
	}

	storeHoldCmd(cmd, flagConfig)

	parent.AddCommand(cmd)
}
