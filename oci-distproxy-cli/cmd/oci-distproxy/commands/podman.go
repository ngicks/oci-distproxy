package commands

import (
	"errors"

	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

const podmanLong = `podman serves the store on a random port of 127.0.0.1 and runs podman
with the arguments after --. podman gets a registries.conf written for the
run: every registry host the store holds goes to the local server, and every
other registry is blocked as far as podman allows. Hosts without a dot, such
as localhost:5000, cannot be blocked. Image refs need their full name.

The exit code is the exit code of podman. A failure of the wrapper itself
exits with 125.`

const podmanExample = `  oci-distproxy podman --dir ./store -- \
    run --rm docker.io/library/busybox:latest true
  oci-distproxy podman --dir ./store --layout flat --read-only -- \
    pull docker.io/library/busybox:latest`

func podmanCmd(parent *cobra.Command, flagConfig *string) {
	// read-only is a plain flag of this command. The generated flags of
	// ServeConfigPartial would also add --addr, which a session ignores.
	var flagReadOnly bool

	cmd := &cobra.Command{
		Use:                   "podman [flags] -- <podman command>...",
		Short:                 "Run podman against a store",
		Long:                  podmanLong,
		Example:               podmanExample,
		DisableFlagsInUseLine: true,
		Args:                  podmanArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPodman(cmd, args, *flagConfig, flagReadOnly)
		},
	}

	cmd.Flags().BoolVar(&flagReadOnly, "read-only", false, "reject every write to the store")

	// runPodman reads the store and podman flags back through FromFlagSet.
	// RegisterFlags keeps nothing of its receiver.
	(&distproxy.StoreConfigPartial{}).RegisterFlags(cmd.Flags())
	(&distproxy.S3ConfigPartial{}).RegisterFlags(cmd.Flags())
	(&distproxy.PodmanConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.PodmanWrapperError(err)
	})

	parent.AddCommand(cmd)
}

// podmanArgs takes the podman command after -- only. A word before -- would
// be ambiguous with a subcommand of the wrapper.
func podmanArgs(cmd *cobra.Command, args []string) error {
	dash := cmd.ArgsLenAtDash()

	switch {
	case dash < 0 && len(args) == 0:
		return cli.PodmanWrapperError(errors.New(
			"no podman command: usage: oci-distproxy podman [flags] -- <podman arguments>",
		))
	case dash < 0 || dash > 0:
		return cli.PodmanWrapperError(errors.New(
			"put the podman command after --: oci-distproxy podman [flags] -- <podman arguments>",
		))
	case len(args) == 0:
		return cli.PodmanWrapperError(errors.New("no podman command after --"))
	}

	return nil
}

func runPodman(cmd *cobra.Command, args []string, flagConfig string, flagReadOnly bool) error {
	code, err := podmanRun(cmd, args, flagConfig, flagReadOnly)

	return cli.PodmanExit(code, err)
}

func podmanRun(
	cmd *cobra.Command,
	args []string,
	flagConfig string,
	flagReadOnly bool,
) (int, error) {
	store, err := storeFlags(cmd)
	if err != nil {
		return 0, err
	}

	var podman distproxy.PodmanConfigPartial
	if err := podman.FromFlagSet(cmd.Flags()); err != nil {
		return 0, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path: flagConfig,
		Flags: distproxy.ConfigPartial{
			Store:  und.Defined(store),
			Podman: und.Defined(podman),
		},
	})
	if err != nil {
		return 0, err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return 0, err
	}

	// Without SetIn, SetOut and SetErr the streams are the *os.File values
	// of the process, which podman gets as they are, so a terminal reaches
	// podman run -it unchanged.
	return distproxy.RunPodman(cmd.Context(), cfg, distproxy.PodmanRun{
		Args:     args,
		ReadOnly: flagReadOnly,
		Stdin:    cmd.InOrStdin(),
		Stdout:   cmd.OutOrStdout(),
		Stderr:   cmd.ErrOrStderr(),
	})
}
