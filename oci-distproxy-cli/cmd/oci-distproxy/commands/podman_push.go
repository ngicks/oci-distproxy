package commands

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func podmanPushCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "push [flags] <image> [-- podman-push-options...]",
		Short: "Push a podman image into a store",
		Long: `push serves the store and runs podman push for one local image. The
destination is always the store, under the original name of the image, so a
later podman pull of that name finds it. The push never reaches a real
registry. The image needs its full name with a registry host, such as
docker.io/example/app:v1, and a tag or none for :latest. The options after
-- pass to podman push. A registry host with a port goes into the store
under an alias: registry.corp:5000/app:v1 becomes registry.corp_5000/app:v1.

Without a store flag and without a store in the config file or the
environment, push writes into the staged store. The staged store is the
directory of staged.dir (OCI_DISTPROXY_STAGED_DIR), else the directory
oci-distproxy/store below the user cache directory, in the registry layout.
On Linux the user cache directory is $XDG_CACHE_HOME, else ~/.cache. push
creates the staged store when it is missing.

Without --compression-format and --compression-level after --, push adds
--compression-format zstd:chunked --compression-level 20. Either option
turns both defaults off, and podman keeps its own default for the other one.
Recompressed layers get new digests, and so does the manifest.

push adds --remove-signatures to every push. podman keeps the signatures of
an image that it pulled with a signature check. oci-distproxy podman pull
--verify is such a pull. podman refuses to push such an image
with recompressed layers. The new layer digests would invalidate the
signatures. The store keeps its own signatures as referrers. A
--remove-signatures or --remove-signatures=<bool> option after -- turns the
default off.

The store must take writes: serve.read_only, a tar store and a url store
without --url-write are refused. With write-once, a push that moves a tag to
other content fails.

The exit code is the exit code of podman. A failure of the wrapper itself
exits with 125.`,
		Example: `  oci-distproxy podman push --dir ./store docker.io/example/app:v1
  oci-distproxy podman push --dir ./store docker.io/example/app:v1 -- \
    --compression-format gzip`,
		DisableFlagsInUseLine: true,
		Args:                  podmanPushArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPodmanPush(cmd, args, *flagConfig)
		},
	}

	registerPodmanFlags(cmd)

	parent.AddCommand(cmd)
}

// podmanPushArgs takes exactly one image before --. podman push takes a
// destination as well, which the wrapper always sets to the store.
func podmanPushArgs(cmd *cobra.Command, args []string) error {
	images, _ := splitAtDash(cmd, args)

	switch len(images) {
	case 0:
		return cli.PodmanWrapperError(errors.New(
			"no image: usage: oci-distproxy podman push [flags] <image> [-- podman-push-options]",
		))
	case 1:
		return nil
	default:
		return cli.PodmanWrapperError(fmt.Errorf(
			"push takes one image, and %q are given: the destination is always the store",
			images,
		))
	}
}

func runPodmanPush(cmd *cobra.Command, args []string, flagConfig string) error {
	cfg, err := podmanConfig(cmd, flagConfig)
	if err != nil {
		return cli.PodmanWrapperError(err)
	}

	images, options := splitAtDash(cmd, args)

	return cli.PodmanExit(distproxy.PodmanPush(cmd.Context(), cfg, distproxy.PodmanPushRun{
		Image:  images[0],
		Args:   options,
		Stdout: cmd.OutOrStdout(),
		Stderr: cmd.ErrOrStderr(),
	}))
}
