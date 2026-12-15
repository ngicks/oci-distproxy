package commands

import (
	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func pruneCmd(parent *cobra.Command, flagConfig *string) {
	var (
		// yes stays a flag of the command and is no config key. A
		// confirmation of a removal set in a config file or the environment
		// would remove files on every later run without anyone asking for it.
		flagYes bool
	)

	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove what an interrupted push left in an export store",
		Long: `prune lists what an interrupted push left in a store: pool blobs
that no ref reaches, upload leftovers under .uploads and the temporary files
of interrupted writes. Without --yes it changes nothing. With --yes it
removes the files the report lists and the empty directories that finished
uploads leave under .uploads.

prune takes a store directory or an s3 store of the layout modified-oci or
flat. It never touches a store of the layout registry, and it refuses a tar,
url or ssh store.
Pass --layout, because the default layout is registry.

prune is offline. No server may run on the store while prune runs: a blob
that a running server has just received looks floating and would be
removed.`,
		Example: `  oci-distproxy prune --dir ./store --layout flat
  oci-distproxy prune --dir ./store --layout flat --yes
  oci-distproxy prune --s3-bucket images --s3-prefix stores/a --layout flat`,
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
	(&distproxy.S3ConfigPartial{}).RegisterFlags(cmd.Flags())

	// prune refuses a tar, url or ssh store. The flags stay registered so
	// that Prune names them in its refusal, and are hidden so that the help
	// offers only what prune takes. MarkHidden fails only for a flag that
	// RegisterFlags did not add, which is a bug of this file.
	for _, name := range []string{"tar", "url", "url-write", "stage-dir", "ssh"} {
		if err := cmd.Flags().MarkHidden(name); err != nil {
			panic(err)
		}
	}

	parent.AddCommand(cmd)
}

func runPrune(cmd *cobra.Command, _ []string, flagConfig string, flagYes bool) error {
	store, err := storeFlags(cmd)
	if err != nil {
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

	res, err := distproxy.Prune(cmd.Context(), cfg.Store, flagYes, cmd.ErrOrStderr())

	return cli.RenderPrune(cmd.OutOrStdout(), res, err)
}
