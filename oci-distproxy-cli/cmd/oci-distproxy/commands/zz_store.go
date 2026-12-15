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

// registerSshFlags defines the flags of the ssh and scp sections, which an
// --ssh store reads. A copy command defines them once for both sides.
// RegisterFlags keeps nothing of its receiver.
func registerSshFlags(f distproxy.PartialFlagSet) {
	(&distproxy.SshConfigPartial{}).RegisterFlags(f)
	(&distproxy.ScpConfigPartial{}).RegisterFlags(f)
}

// readSshFlags reads the flags of registerSshFlags back from f into the ssh
// and scp sections of flags.
func readSshFlags(f distproxy.PartialFlagSet, flags *distproxy.ConfigPartial) error {
	var ssh distproxy.SshConfigPartial
	if err := ssh.FromFlagSet(f); err != nil {
		return err
	}

	var scp distproxy.ScpConfigPartial
	if err := scp.FromFlagSet(f); err != nil {
		return err
	}

	flags.Ssh, flags.Scp = und.Defined(ssh), und.Defined(scp)

	return nil
}

// storeConfig loads the config of a command with the store flags of cmd on
// top, and writes the warnings to the stderr of cmd. With storeFlagsOnly the
// store comes from the flags alone.
func storeConfig(
	cmd *cobra.Command,
	flagConfig string,
	storeFlagsOnly bool,
) (distproxy.Config, error) {
	store, err := storeFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:           flagConfig,
		Flags:          distproxy.ConfigPartial{Store: und.Defined(store)},
		StoreFlagsOnly: storeFlagsOnly,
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

// registerPodmanFlags defines the store, s3, ssh and podman flags of a
// podman command, and makes a flag error a failure of the wrapper.
// podmanConfig reads the flags back through FromFlagSet. RegisterFlags keeps
// nothing of its receiver.
func registerPodmanFlags(cmd *cobra.Command) {
	registerStoreFlags(cmd.Flags())
	registerSshFlags(cmd.Flags())
	(&distproxy.PodmanConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.PodmanWrapperError(err)
	})
}

// podmanConfig loads the config of a podman command with the flags of
// registerPodmanFlags on top, and writes the warnings to the stderr of cmd.
func podmanConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	var podman distproxy.PodmanConfigPartial
	if err := podman.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	return loadPodmanConfig(cmd, flagConfig, podman, distproxy.ConfigPartial{})
}

// loadPodmanConfig loads the config of a podman command with the store and
// ssh flags of cmd, podman and the other sections of flags on top, and
// writes the warnings to the stderr of cmd.
func loadPodmanConfig(
	cmd *cobra.Command,
	flagConfig string,
	podman distproxy.PodmanConfigPartial,
	flags distproxy.ConfigPartial,
) (distproxy.Config, error) {
	store, err := storeFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	flags.Store = und.Defined(store)
	flags.Podman = und.Defined(podman)

	if err := readSshFlags(cmd.Flags(), &flags); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: flags,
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
	registerSshFlags(cmd.Flags())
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

	flags := distproxy.ConfigPartial{
		Copy:   und.Defined(copyPartial),
		Skopeo: und.Defined(skopeo),
	}
	if err := readSshFlags(cmd.Flags(), &flags); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: flags,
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

// registerOrasCopyFlags defines the flags of both copy sides and the oras
// flags, and makes a flag error a failure of the wrapper. orasCopyConfig
// reads them back.
func registerOrasCopyFlags(cmd *cobra.Command) {
	registerCopyFlags(cmd)
	registerSshFlags(cmd.Flags())
	(&distproxy.OrasConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.SkopeoWrapperError(err)
	})
}

// orasCopyConfig loads the config of oras cp with the flags of
// registerOrasCopyFlags on top, and writes the warnings to the stderr of cmd.
func orasCopyConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	copyPartial, err := copyFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	var oras distproxy.OrasConfigPartial
	if err := oras.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	flags := distproxy.ConfigPartial{
		Copy: und.Defined(copyPartial),
		Oras: und.Defined(oras),
	}
	if err := readSshFlags(cmd.Flags(), &flags); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: flags,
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

// registerGpgFlags defines the store, s3, ssh and skopeo flags of a gpg
// command and the flags of its own gpg section, and makes a flag error a
// failure of the wrapper. gpgConfig reads them back.
func registerGpgFlags(cmd *cobra.Command, gpg flagRegisterer) {
	registerStoreFlags(cmd.Flags())
	registerSshFlags(cmd.Flags())
	(&distproxy.SkopeoConfigPartial{}).RegisterFlags(cmd.Flags())
	gpg.RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.SkopeoWrapperError(err)
	})
}

// flagRegisterer is a partial config section with flags.
type flagRegisterer interface {
	RegisterFlags(f distproxy.PartialFlagSet)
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

	// FromFlagSet reads a flag only when it is set, so the section of the
	// other command stays undefined.
	var sign distproxy.GpgSignConfigPartial
	if err := sign.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	var verify distproxy.GpgVerifyConfigPartial
	if err := verify.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	flags := distproxy.ConfigPartial{
		Store:  und.Defined(store),
		Skopeo: und.Defined(skopeo),
		Gpg: und.Defined(distproxy.GpgConfigPartial{
			Sign:   und.Defined(sign),
			Verify: und.Defined(verify),
		}),
	}
	if err := readSshFlags(cmd.Flags(), &flags); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: flags,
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

// registerOrasStoreFlags defines the store, s3, ssh and oras flags of a
// single-store oras command, and makes a flag error a failure of the
// wrapper. orasStoreConfig reads them back.
func registerOrasStoreFlags(cmd *cobra.Command) {
	registerStoreFlags(cmd.Flags())
	registerSshFlags(cmd.Flags())
	(&distproxy.OrasConfigPartial{}).RegisterFlags(cmd.Flags())

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return cli.SkopeoWrapperError(err)
	})
}

// orasStoreConfig loads the config of a single-store oras command with the
// flags of registerOrasStoreFlags on top, and writes the warnings to the
// stderr of cmd.
func orasStoreConfig(cmd *cobra.Command, flagConfig string) (distproxy.Config, error) {
	store, err := storeFlags(cmd)
	if err != nil {
		return distproxy.Config{}, err
	}

	var oras distproxy.OrasConfigPartial
	if err := oras.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.Config{}, err
	}

	flags := distproxy.ConfigPartial{
		Store: und.Defined(store),
		Oras:  und.Defined(oras),
	}
	if err := readSshFlags(cmd.Flags(), &flags); err != nil {
		return distproxy.Config{}, err
	}

	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{
		Path:  flagConfig,
		Flags: flags,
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
