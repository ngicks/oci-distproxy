package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

func scpPullCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "pull [flags] <host> <ref>... [-- podman-pull-options...]",
		Short: "Copy podman images of another node into the podman storage of this node",
		Long: `pull copies the image refs from the podman storage of the far node <host>
into the podman storage of this node. The far node first runs the
equivalent of oci-distproxy podman push <ref> for each ref through ssh,
which saves the image into its staged store. This node then runs the
equivalent of oci-distproxy podman pull --ssh <host> <ref>..., which reads
the far staged store over SFTP. Each ref needs its full name with a
registry host and a tag or a digest, such as docker.io/library/ubuntu:24.04.
The options after -- pass to podman pull of this node.

A partial pull of the zstd:chunked layers needs the overlay storage driver
and enable_partial_images = "true" in the storage.conf of this node. When
podman info names another driver, pull prints one note and podman pulls
whole layers.

The exit code is the exit code of the podman that failed, on either node. A
failure of the wrapper itself exits with 125: a missing ssh, a failure of
ssh, a far node without oci-distproxy or with one too old for scp, and an
interrupt during a far command.`,
		Example: `  oci-distproxy scp pull build-host docker.io/example/app:v1
  oci-distproxy scp pull user@build-host docker.io/example/app:v1 \
    docker.io/example/db:v2 -- --quiet`,
		DisableFlagsInUseLine: true,
		Args:                  scpArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runScp(cmd, args, *flagConfig, distproxy.ScpPull)
		},
	}

	registerScpFlags(cmd)

	parent.AddCommand(cmd)
}
