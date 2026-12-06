package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func podmanPullCmd(parent *cobra.Command, flagConfig *string) {
	var flagAll bool

	cmd := &cobra.Command{
		Use:   "pull [flags] [ref...] [-- podman-pull-options...]",
		Short: "Pull images of a store into podman",
		Long: `pull serves the store read-only and runs podman pull for the image refs.
Each ref needs its full name with a registry host, such as
docker.io/library/ubuntu:24.04. A ref without tag and digest pulls :latest.
The options after -- pass to podman pull.

--all pulls every tag of the store. It takes no ref and needs the flat or the
modified-oci layout. Manifests without a tag are not pulled.

podman cannot list tags behind the generated registries.conf, so pull
expands --all-tags (or -a) after -- itself: each ref then names a repository
without tag, and pull passes every tag of that repository in the store.

The store holds a registry host with a port under an alias:
registry.corp:5000 becomes registry.corp_5000. Refs name the real host, and
pull translates. pull refuses a registry host given as an IPv6 address.

The exit code is the exit code of podman. A failure of the wrapper itself
exits with 125.`,
		Example: `  oci-distproxy podman pull --dir ./store --layout flat \
    docker.io/library/ubuntu:24.04
  oci-distproxy podman pull --dir ./store --layout flat \
    docker.io/library/ubuntu:24.04 -- --platform linux/arm64
  oci-distproxy podman pull --dir ./store --layout flat --all`,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPodmanPull(cmd, args, *flagConfig, flagAll)
		},
	}

	cmd.Flags().BoolVar(&flagAll, "all", false, "pull every tag of the store")
	registerPodmanFlags(cmd)

	parent.AddCommand(cmd)
}

func runPodmanPull(cmd *cobra.Command, args []string, flagConfig string, flagAll bool) error {
	cfg, err := podmanConfig(cmd, flagConfig)
	if err != nil {
		return cli.PodmanWrapperError(err)
	}

	refs, options := splitAtDash(cmd, args)

	return cli.PodmanExit(distproxy.PodmanPull(cmd.Context(), cfg, distproxy.PodmanPullRun{
		Refs:   refs,
		All:    flagAll,
		Args:   options,
		Stdout: cmd.OutOrStdout(),
		Stderr: cmd.ErrOrStderr(),
	}))
}
