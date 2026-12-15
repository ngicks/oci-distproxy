package commands

import (
	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func serveCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:               "serve",
		Short:             "Serve a store as an OCI registry on its own",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServe(cmd, args, *flagConfig)
		},
	}

	// The flags of the config. runServe reads them back through FromFlagSet.
	// RegisterFlags keeps nothing of its receiver.
	(&distproxy.StoreConfigPartial{}).RegisterFlags(cmd.Flags())
	// The generated RegisterFlags of a partial type leaves out the flags of
	// its nested partial types.
	(&distproxy.S3ConfigPartial{}).RegisterFlags(cmd.Flags())
	(&distproxy.ServeConfigPartial{}).RegisterFlags(cmd.Flags())
	registerSshFlags(cmd.Flags())

	parent.AddCommand(cmd)
}

func runServe(cmd *cobra.Command, _ []string, flagConfig string) error {
	store, err := storeFlags(cmd)
	if err != nil {
		return err
	}

	var serve distproxy.ServeConfigPartial
	if err := serve.FromFlagSet(cmd.Flags()); err != nil {
		return err
	}

	flags := distproxy.ConfigPartial{
		Store: und.Defined(store),
		Serve: und.Defined(serve),
	}
	if err := readSshFlags(cmd.Flags(), &flags); err != nil {
		return err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: flags,
	})
	if err != nil {
		return err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return err
	}

	return distproxy.Serve(cmd.Context(), cfg, cmd.ErrOrStderr())
}
