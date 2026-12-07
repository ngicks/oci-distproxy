package commands

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func gpgSignCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "sign [flags] ref...",
		Short: "Sign images of a store and store the signatures in it",
		Long: `sign signs the manifest of each image ref with the key --key of the GnuPG
keyring and stores the signature in the store as a referrer of the manifest.
For a multi-platform image it signs the index and every manifest reachable
from it, nested indexes included. A manifest that already has a signature of
the key for the same ref is not signed again. The store must take writes.
The wrapper opens the store in process and listens on no port.

Each ref needs its full name with a registry host, such as
docker.io/library/busybox:1.37.0. The signature names the ref in that form
with the real registry host. A ref without tag and digest names :latest. A
tag ref and a digest ref of one image are different identities, and verify
needs the ref that was signed.

--key (gpg.sign.key) takes the full fingerprint of the key. The passphrase
comes from the gpg agent, which may ask on the terminal, or from the file of
--passphrase-file (gpg.sign.passphrase_file). GNUPGHOME selects another
keyring.

The report goes to standard error. The exit code is 0 when every ref was
signed and 1 when a ref failed. A failure of the wrapper itself exits with
125.`,
		Example: `  oci-distproxy gpg sign --dir ./store \
    --key 0123456789ABCDEF0123456789ABCDEF01234567 docker.io/library/busybox:1.37.0
  oci-distproxy gpg sign --dir ./store --key <fingerprint> \
    --passphrase-file ./pass registry.corp:5000/team/app:v1`,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGpg(cmd, args, *flagConfig, distproxy.GpgSign)
		},
	}

	registerGpgFlags(cmd, &distproxy.GpgSignConfigPartial{})

	parent.AddCommand(cmd)
}

// runGpg loads the config of a gpg command and runs gpg with it.
func runGpg(
	cmd *cobra.Command,
	args []string,
	flagConfig string,
	gpg func(ctx context.Context, cfg distproxy.Config, run distproxy.GpgRun) (int, error),
) error {
	cfg, err := gpgConfig(cmd, flagConfig)
	if err != nil {
		return cli.SkopeoWrapperError(err)
	}

	// Without SetIn the standard input is the *os.File of the process, which
	// skopeo gets as it is for a terminal pinentry.
	return cli.SkopeoExit(gpg(cmd.Context(), cfg, distproxy.GpgRun{
		Refs:   args,
		Stdin:  cmd.InOrStdin(),
		Stderr: cmd.ErrOrStderr(),
	}))
}
