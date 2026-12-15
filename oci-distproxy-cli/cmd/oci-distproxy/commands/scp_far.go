package commands

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// scpFarCmd adds the far side of scp pull and scp push. scp of another node
// runs them through ssh. They are a protocol between two oci-distproxy
// binaries and stay out of the help.
func scpFarCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:    "far",
		Short:  "Run the far side of scp on this node",
		Hidden: true,
		// A newer scp may send a verb this binary does not know. The error
		// names it as cobra names an unknown command, so the other node
		// reads this binary as too old.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cli.PodmanWrapperError(
				fmt.Errorf("unknown command %q for %q", args, cmd.CommandPath()),
			)
		},
	}

	for _, verb := range []struct {
		use, short string
		run        func(context.Context, distproxy.Config, distproxy.ScpFarRun) (int, error)
	}{
		{
			"push <ref>...", "Push podman images of this node into its staged store",
			distproxy.ScpFarPush,
		},
		{
			"pull <ref>...", "Pull images of the staged store of this node into podman",
			distproxy.ScpFarPull,
		},
	} {
		sub := &cobra.Command{
			Use:               verb.use,
			Short:             verb.short,
			Args:              scpFarArgs,
			ValidArgsFunction: cobra.NoFileCompletions,
			RunE: func(cmd *cobra.Command, args []string) error {
				return runScpFar(cmd, args, *flagConfig, verb.run)
			},
		}

		sub.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
			return cli.PodmanWrapperError(err)
		})

		cmd.AddCommand(sub)
	}

	parent.AddCommand(cmd)
}

// scpFarArgs takes at least one ref.
func scpFarArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.MinimumNArgs(1)(cmd, args); err != nil {
		return cli.PodmanWrapperError(err)
	}

	return nil
}

// runScpFar runs run with the refs of args. The far side takes no store from
// the config file or the environment, because it always uses the staged
// store. The staged section stays, so staged.dir of this node locates the
// staged store.
func runScpFar(
	cmd *cobra.Command,
	args []string,
	flagConfig string,
	run func(context.Context, distproxy.Config, distproxy.ScpFarRun) (int, error),
) error {
	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:           flagConfig,
		StoreFlagsOnly: true,
	})
	if err != nil {
		return cli.PodmanWrapperError(err)
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return cli.PodmanWrapperError(err)
	}

	return cli.PodmanExit(run(cmd.Context(), cfg, distproxy.ScpFarRun{
		Refs:   args,
		Stdin:  cmd.InOrStdin(),
		Stdout: cmd.OutOrStdout(),
		Stderr: cmd.ErrOrStderr(),
	}))
}
