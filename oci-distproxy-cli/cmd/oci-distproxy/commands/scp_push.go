package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

func scpPushCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "push [flags] <host> <ref>... [-- podman-push-options...]",
		Short: "Copy podman images of this node into the podman storage of another node",
		Long: `push copies the image refs from the podman storage of this node into the
podman storage of the far node <host>. For each ref, this node runs the
equivalent of oci-distproxy podman push --ssh <host> <ref>, which writes the
image into the staged store of the far node over SFTP. The far node then
runs the equivalent of oci-distproxy podman pull <ref>... through ssh from
its staged store.
Each ref needs its full name with a registry host and a tag or a digest,
such as docker.io/example/app:v1. The options after -- pass to podman push of this
node.

The exit code is the exit code of the podman that failed, on either node. A
failure of the wrapper itself exits with 125: a missing ssh, a failure of
ssh, a far node without oci-distproxy or with one too old for scp, and an
interrupt during a far command.`,
		Example: `  oci-distproxy scp push build-host docker.io/example/app:v1
  oci-distproxy scp push user@build-host docker.io/example/app:v1 -- \
    --compression-format gzip`,
		DisableFlagsInUseLine: true,
		Args:                  scpArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runScp(cmd, args, *flagConfig, distproxy.ScpPush)
		},
	}

	registerScpFlags(cmd)

	parent.AddCommand(cmd)
}
