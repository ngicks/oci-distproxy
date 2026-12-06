package commands

import (
	"github.com/spf13/cobra"
)

func gpgCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "gpg",
		Short: "Sign and verify images of a store with GnuPG keys",
		Long: `gpg signs images of a store with a key of the GnuPG keyring and verifies
them against trusted public keys. Each signature is a simple signing
signature, stored in the store as a referrer of the signed manifest.
skopeo standalone-sign and skopeo standalone-verify create and check the
signatures, so skopeo and GnuPG must be installed.`,
	}

	gpgSignCmd(cmd, flagConfig)
	gpgVerifyCmd(cmd, flagConfig)

	parent.AddCommand(cmd)
}
