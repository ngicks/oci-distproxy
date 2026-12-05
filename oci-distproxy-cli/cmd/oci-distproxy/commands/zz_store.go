package commands

import (
	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

// storeFlags reads the store flags of cmd, the s3 flags included, back
// through FromFlagSet.
func storeFlags(cmd *cobra.Command) (distproxy.StoreConfigPartial, error) {
	var store distproxy.StoreConfigPartial
	if err := store.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.StoreConfigPartial{}, err
	}

	var s3 distproxy.S3ConfigPartial
	if err := s3.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.StoreConfigPartial{}, err
	}

	store.S3 = und.Defined(s3)

	return store, nil
}
