package commands

import (
	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// storeFlags reads the store flags of cmd, the s3 flags included, back
// through FromFlagSet.
func storeFlags(cmd *cobra.Command) (distproxy.StoreConfigPartial, error) {
	return readStoreFlags(cmd.Flags())
}

// registerStoreFlags defines the store flags, the s3 flags included, on f.
// RegisterFlags keeps nothing of its receiver.
func registerStoreFlags(f distproxy.PartialFlagSet) {
	(&distproxy.StoreConfigPartial{}).RegisterFlags(f)
	(&distproxy.S3ConfigPartial{}).RegisterFlags(f)
}

// readStoreFlags reads the flags of registerStoreFlags back from f.
func readStoreFlags(f distproxy.PartialFlagSet) (distproxy.StoreConfigPartial, error) {
	var store distproxy.StoreConfigPartial
	if err := store.FromFlagSet(f); err != nil {
		return distproxy.StoreConfigPartial{}, err
	}

	var s3 distproxy.S3ConfigPartial
	if err := s3.FromFlagSet(f); err != nil {
		return distproxy.StoreConfigPartial{}, err
	}

	store.S3 = und.Defined(s3)

	return store, nil
}

// registerPodmanFlags defines the store, s3 and podman flags of a podman
// command, and makes a flag error a failure of the wrapper. podmanConfig
// reads the flags back through FromFlagSet. RegisterFlags keeps nothing of
// its receiver.
func registerPodmanFlags(cmd *cobra.Command) {
	registerStoreFlags(cmd.Flags())
	(&distproxy.PodmanConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.PodmanWrapperError(err)
	})
}

// podmanConfig loads the config of a podman command with the flags of
// registerPodmanFlags on top, and writes the warnings to the stderr of cmd.
func podmanConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	store, err := storeFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	var podman distproxy.PodmanConfigPartial
	if err := podman.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path: flagConfig,
		Flags: distproxy.ConfigPartial{
			Store:  und.Defined(store),
			Podman: und.Defined(podman),
		},
	})
	if err != nil {
		return distproxy.Config{}, err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return distproxy.Config{}, err
	}

	return cfg, nil
}

// splitAtDash splits args into the words before -- and the words after it.
func splitAtDash(cmd *cobra.Command, args []string) (before, after []string) {
	dash := cmd.ArgsLenAtDash()
	if dash < 0 {
		return args, nil
	}

	return args[:dash], args[dash:]
}

// registerSkopeoCopyFlags defines the flags of both copy sides and the
// skopeo flags, and makes a flag error a failure of the wrapper.
// skopeoCopyConfig reads them back.
func registerSkopeoCopyFlags(cmd *cobra.Command) {
	registerCopyFlags(cmd)
	(&distproxy.SkopeoConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.SkopeoWrapperError(err)
	})
}

// skopeoCopyConfig loads the config of skopeo copy with the flags of
// registerSkopeoCopyFlags on top, and writes the warnings to the stderr of
// cmd.
func skopeoCopyConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	copyPartial, err := copyFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	var skopeo distproxy.SkopeoConfigPartial
	if err := skopeo.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path: flagConfig,
		Flags: distproxy.ConfigPartial{
			Copy:   und.Defined(copyPartial),
			Skopeo: und.Defined(skopeo),
		},
	})
	if err != nil {
		return distproxy.Config{}, err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return distproxy.Config{}, err
	}

	return cfg, nil
}

// registerGpgFlags defines the store, s3 and skopeo flags of a gpg command
// and the gpg flags names, and makes a flag error a failure of the wrapper.
// gpgConfig reads them back.
//
// The generated RegisterFlags defines every flag of the gpg section, and
// sign and verify each take only some of them. The flags are defined on a
// scratch command, and only names move to cmd, so that a flag of the other
// command is refused as unknown instead of being ignored.
func registerGpgFlags(cmd *cobra.Command, names ...string) {
	registerStoreFlags(cmd.Flags())
	(&distproxy.SkopeoConfigPartial{}).RegisterFlags(cmd.Flags())

	scratch := &cobra.Command{}
	(&distproxy.GpgConfigPartial{}).RegisterFlags(scratch.Flags())

	for _, name := range names {
		f := scratch.Flags().Lookup(name)
		if f == nil {
			// The gpg section has no flag of this name, which is a bug of the
			// caller.
			panic("registerGpgFlags: no gpg flag " + name)
		}

		cmd.Flags().AddFlag(f)
	}

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.SkopeoWrapperError(err)
	})
}

// gpgConfig loads the config of a gpg command with the flags of
// registerGpgFlags on top, and writes the warnings to the stderr of cmd.
func gpgConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	store, err := storeFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	var skopeo distproxy.SkopeoConfigPartial
	if err := skopeo.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	// FromFlagSet reads a flag only when it is set, so the flags that cmd
	// lacks stay undefined.
	var gpg distproxy.GpgConfigPartial
	if err := gpg.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path: flagConfig,
		Flags: distproxy.ConfigPartial{
			Store:  und.Defined(store),
			Skopeo: und.Defined(skopeo),
			Gpg:    und.Defined(gpg),
		},
	})
	if err != nil {
		return distproxy.Config{}, err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	if err := cfg.Validate(); err != nil {
		return distproxy.Config{}, err
	}

	return cfg, nil
}
