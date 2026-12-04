package commands

import (
	"errors"

	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

const pruneLong = `prune lists what an interrupted push left in a store directory: pool blobs
that no ref reaches, upload leftovers under .uploads and the temporary files
of interrupted writes. Without --yes it changes nothing. With --yes it
removes the files the report lists.

prune takes a store directory of the layout modified-oci or flat. It never
touches a store of the layout registry, and it refuses a tar or url store.
Pass --layout, because the default layout is registry.

prune is offline. No server may run on the store while prune runs: a blob
that a running server has just received looks floating and would be
removed.`

const pruneExample = `  oci-distproxy prune --dir ./store --layout flat
  oci-distproxy prune --dir ./store --layout flat --yes`

func pruneCmd(parent *cobra.Command, flagConfig *string) {
	// yes stays a flag of the command and is no config key: a confirmation
	// of a removal set in a config file or the environment would remove
	// files on every later run without anyone asking for it.
	var flagYes bool

	cmd := &cobra.Command{
		Use:               "prune",
		Short:             "Remove what an interrupted push left in an export store",
		Long:              pruneLong,
		Example:           pruneExample,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPrune(cmd, args, *flagConfig, flagYes)
		},
	}

	cmd.Flags().BoolVar(&flagYes, "yes", false, "remove what the report lists")

	// runPrune reads the store flags back through FromFlagSet.
	// RegisterFlags keeps nothing of its receiver.
	(&distproxy.StoreConfigPartial{}).RegisterFlags(cmd.Flags())

	parent.AddCommand(cmd)
}

func runPrune(cmd *cobra.Command, _ []string, flagConfig string, flagYes bool) error {
	var store distproxy.StoreConfigPartial
	if err := store.FromFlagSet(cmd.Flags()); err != nil {
		return err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: distproxy.ConfigPartial{Store: und.Defined(store)},
	})
	if err != nil {
		return err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return err
	}

	res, err := distproxy.Prune(cmd.Context(), cfg.Store, flagYes)
	if err != nil && res.Outcome != distproxy.PruneIncomplete {
		return err
	}

	return errors.Join(err, cli.RenderPrune(cmd.OutOrStdout(), res))
}
