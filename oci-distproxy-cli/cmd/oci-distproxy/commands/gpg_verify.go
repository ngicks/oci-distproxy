package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

func gpgVerifyCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "verify [flags] ref...",
		Short: "Verify the signatures of images of a store",
		Long: `verify checks the manifest of each image ref against the signatures stored
as its referrers. A manifest passes when skopeo standalone-verify accepts one
of its signatures for the ref and a trusted key. A ref passes when its
manifest passes and, for a multi-platform image, every manifest of the index
passes. The store is served read-only.

Trust comes from the flags only, never from the store. --key-file names a
file of trusted public keys, and every key of it is trusted unless
--fingerprint narrows them. Without --key-file, --fingerprint names trusted
keys of the GnuPG keyring. One of them is required.

Each ref needs its full name with a registry host, as for sign, and must be
the ref that was signed: a signature for another tag fails.

The report goes to standard error. The exit code is 0 when every ref passed
and 1 when a ref failed. A failure of the wrapper itself exits with 125.`,
		Example: `  oci-distproxy gpg verify --dir ./store --key-file ./trusted.gpg \
    docker.io/library/busybox:latest
  oci-distproxy gpg verify --dir ./store --fingerprint <fingerprint>,<fingerprint> \
    docker.io/library/busybox:latest`,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGpg(cmd, args, *flagConfig, distproxy.GpgVerify)
		},
	}

	registerGpgFlags(cmd, &distproxy.GpgVerifyConfigPartial{})

	parent.AddCommand(cmd)
}
