package commands

import (
	"github.com/ngicks/option/und"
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

Without a store flag and without a store in the config file or the
environment, pull reads the staged store. The staged store is the directory
of staged.dir (OCI_DISTPROXY_STAGED_DIR), else the directory
oci-distproxy/store below the user cache directory, in the registry layout.
On Linux the user cache directory is $XDG_CACHE_HOME, else ~/.cache. pull
never creates the staged store.

--all pulls every tag of the store. It takes no ref and needs the flat or the
modified-oci layout. Manifests without a tag are not pulled.

podman cannot list tags behind the generated registries.conf, so pull
expands --all-tags (or -a) after -- itself: each ref then names a repository
without tag, and pull passes every tag of that repository in the store.

The store holds a registry host with a port under an alias:
registry.corp:5000 becomes registry.corp_5000. Refs name the real host, and
pull translates. pull refuses a registry host given as an IPv6 address.

--verify makes podman check the GPG signatures that oci-distproxy gpg sign
stored. podman then requires a signature of a key of --key-file
(gpg.verify.key_file) on the manifest it pulls for its platform. The
signature must name the given ref. A pull by digest accepts a signature of
any tag of the same repository. The wrapper hands podman a policy for the
run. podman gets the policy by --signature-policy and by
CONTAINERS_POLICY_JSON. The policy replaces the policy of the user. The
policy rejects every unsigned image. The policy trusts every key of the key
file. A policy cannot pin fingerprints. --verify therefore refuses
configured fingerprints. --verify also refuses a --signature-policy option
after --.

podman.verify (OCI_DISTPROXY_PODMAN_VERIFY) turns --verify on for every
oci-distproxy podman pull. --verify=false turns it off. The pass-through
form oci-distproxy podman -- pull ignores podman.verify and prints a
warning.

The exit code is the exit code of podman. A failure of the wrapper itself
exits with 125.`,
		Example: `  oci-distproxy podman pull --dir ./store --layout flat \
    docker.io/library/ubuntu:24.04
  oci-distproxy podman pull --dir ./store --verify --key-file ./trusted.gpg \
    docker.io/library/busybox:1.37.0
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
	cmd.Flags().Bool(flagVerify, false, "require a signature of a key of --key-file on each image")
	registerPodmanFlags(cmd)
	(&distproxy.GpgVerifyConfigPartial{}).RegisterFlags(cmd.Flags())

	parent.AddCommand(cmd)
}

// flagVerify names the --verify flag of podman pull.
const flagVerify = "verify"

func runPodmanPull(cmd *cobra.Command, args []string, flagConfig string, flagAll bool) error {
	cfg, err := podmanPullConfig(cmd, flagConfig)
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

// podmanPullConfig is podmanConfig with --verify and the flags of the
// gpg.verify section on top. --verify counts only when given, so that the
// flag overrides podman.verify of the file and the environment both ways.
func podmanPullConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	var podman distproxy.PodmanConfigPartial
	if err := podman.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	if cmd.Flags().Changed(flagVerify) {
		verify, err := cmd.Flags().GetBool(flagVerify)
		if err != nil {
			return distproxy.Config{}, err
		}

		podman.Verify = und.Defined(verify)
	}

	var verify distproxy.GpgVerifyConfigPartial
	if err := verify.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	return loadPodmanConfig(cmd, flagConfig, podman, distproxy.ConfigPartial{
		Gpg: und.Defined(distproxy.GpgConfigPartial{Verify: und.Defined(verify)}),
	})
}
