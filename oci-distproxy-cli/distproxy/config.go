package distproxy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ngicks/kama/kamalib/pkg/unknownkey"
	"github.com/ngicks/option/und"
)

const (
	// EnvConfigPath names the config-file-path override read by configPath.
	// It is the one variable read by hand: the path is needed before the
	// file is read and is not a Config field. Every other variable lives in
	// the env and envPrefix tags of Config.
	EnvConfigPath = "OCI_DISTPROXY_CONF"

	// EnvPrefix is prepended to every tag-declared variable, yielding
	// OCI_DISTPROXY_STORE_DIR, OCI_DISTPROXY_SERVE_ADDR and so on.
	EnvPrefix = "OCI_DISTPROXY_"

	// defaultConfigDir is the directory under os.UserConfigDir() holding the
	// default config file.
	defaultConfigDir = "oci-distproxy"
)

// ErrUnknownKey is wrapped by the warning about a key of the config file
// that names no field.
var ErrUnknownKey = errors.New("oci-distproxy: unknown config key")

// Config is the configuration of oci-distproxy after every layer is applied:
// defaults < config file < environment < explicitly set flags.
//
// The partial generator of kamalib derives ConfigPartial from it. Every
// layer decodes into a ConfigPartial and merges through it. The env and
// envPrefix tags name the variables of the environment layer.
//
//kama:partial
//kama:fieldtree config
type Config struct {
	// Store locates the store and names its layout.
	Store StoreConfig `json:"store" yaml:"store" envPrefix:"STORE_"`
	// Staged locates the staged store.
	Staged StagedConfig `json:"staged" yaml:"staged" envPrefix:"STAGED_"`
	// Serve configures serve.
	Serve ServeConfig `json:"serve" yaml:"serve" envPrefix:"SERVE_"`
	// Podman configures the podman wrapper.
	Podman PodmanConfig `json:"podman" yaml:"podman" envPrefix:"PODMAN_"`
	// Copy names the two sides of skopeo copy and oras cp.
	Copy CopyConfig `json:"copy" yaml:"copy" envPrefix:"COPY_"`
	// Skopeo configures the skopeo wrapper.
	Skopeo SkopeoConfig `json:"skopeo" yaml:"skopeo" envPrefix:"SKOPEO_"`
	// Gpg configures gpg sign and gpg verify.
	Gpg GpgConfig `json:"gpg" yaml:"gpg" envPrefix:"GPG_"`
	// Oras configures the oras wrapper.
	Oras OrasConfig `json:"oras" yaml:"oras" envPrefix:"ORAS_"`
	// Ssh configures the ssh command of an --ssh store.
	Ssh SshConfig `json:"ssh" yaml:"ssh" envPrefix:"SSH_"`
	// Scp configures the far node of an --ssh store.
	Scp ScpConfig `json:"scp" yaml:"scp" envPrefix:"SCP_"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// StoreConfig locates the store and names its layout. Exactly one of Dir,
// Tar, Url, S3.Bucket and Ssh locates the store.
type StoreConfig struct {
	// Dir is the store directory.
	//
	//kama:partial:flag name="dir", usage="store directory"
	Dir string `json:"dir" yaml:"dir" env:"DIR"`
	// Tar is a tar file that holds an export store.
	// The store is served read-only.
	//
	//kama:partial:flag name="tar", usage="tar file that holds an export store, read-only"
	Tar string `json:"tar" yaml:"tar" env:"TAR"`
	// Url is the base url of a flat store on an http file server.
	// The store is served read-only unless UrlWrite is set.
	//
	//kama:partial:flag name="url"
	//kama:partial:flag usage="base url of a flat store on an http file server, read-only by default"
	Url string `json:"url" yaml:"url" env:"URL"`
	// UrlWrite writes pushed content to the file server of Url with PUT.
	//
	//kama:partial:flag name="url-write", usage="write to the http file server of a flat store"
	UrlWrite bool `json:"url_write" yaml:"url_write" env:"URL_WRITE"`
	// StageDir holds the uploads in progress of a UrlWrite store.
	// Empty selects a new directory below $TMPDIR for each run.
	//
	//kama:partial:flag name="stage-dir"
	//kama:partial:flag usage="local directory for --url-write uploads, sized for the largest layer"
	StageDir string `json:"stage_dir" yaml:"stage_dir" env:"STAGE_DIR"`
	// S3 locates a store in an S3-compatible bucket.
	S3 S3Config `json:"s3" yaml:"s3" envPrefix:"S3_"`
	// Ssh is a store directory of another node: <host>[:<dir>].
	// The store is reached over SFTP through the ssh command. Without a dir
	// it is the staged store of the far node.
	//
	//kama:partial:flag name="ssh"
	//kama:partial:flag usage="<host>[:<dir>]: store directory of another node over ssh"
	Ssh string `json:"ssh" yaml:"ssh" env:"SSH"`
	// Layout is the store layout: registry, modified-oci or flat.
	//
	//kama:partial:flag name="layout", usage="store layout: registry, modified-oci or flat"
	Layout string `json:"layout" yaml:"layout" env:"LAYOUT"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// StagedConfig locates the staged store, the store of the commands that
// fall back to it when no store location is configured.
//
// It is a section of its own, apart from store, because the far side of an
// --ssh store and of scp drops the store section of its config and still
// uses its staged store.
type StagedConfig struct {
	// Dir is the staged store directory.
	// Empty selects <user cache dir>/oci-distproxy/store.
	Dir string `json:"dir" yaml:"dir" env:"DIR"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// ServeConfig configures the serve subcommand.
type ServeConfig struct {
	// Addr is the listen address.
	//
	//kama:partial:flag name="addr", usage="listen address"
	Addr string `json:"addr" yaml:"addr" env:"ADDR"`
	// ReadOnly rejects every write.
	//
	//kama:partial:flag name="read-only", usage="reject every write"
	ReadOnly bool `json:"read_only" yaml:"read_only" env:"READ_ONLY"`
	// WriteOnce never rewrites stored content.
	//
	//kama:partial:flag name="write-once", usage="never rewrite stored content"
	WriteOnce bool `json:"write_once" yaml:"write_once" env:"WRITE_ONCE"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// DefaultConfig is the lowest layer.
func DefaultConfig() Config {
	return Config{
		Store: StoreConfig{
			Layout: "registry",
		},
		Serve: ServeConfig{
			Addr:      "127.0.0.1:5000",
			WriteOnce: true,
		},
		Podman: PodmanConfig{
			Bin: "podman",
		},
		Copy: CopyConfig{
			Src:  StoreConfig{Layout: "registry"},
			Dest: StoreConfig{Layout: "registry"},
		},
		Skopeo: SkopeoConfig{
			Bin: "skopeo",
		},
		Oras: OrasConfig{
			Bin: "oras",
		},
		Ssh: SshConfig{
			Bin: "ssh",
		},
		Scp: ScpConfig{
			RemoteBin: "oci-distproxy",
		},
	}
}

// LoadConfigOption configures LoadConfig.
type LoadConfigOption struct {
	// Path is the config file. Empty means $OCI_DISTPROXY_CONF, else
	// config.yaml, config.yml or config.json, the first present, under
	// os.UserConfigDir()/oci-distproxy.
	Path string
	// Flags is the layer of the explicitly set flags.
	Flags ConfigPartial
	// StoreFlagsOnly takes the store from the defaults and Flags only. The
	// store of the config file and of the environment is left out. A program
	// that another node starts sets it, so that the store the other node
	// names is the store it gets. The staged section stays, so that the
	// staged store of the other node is the one its own config names.
	StoreFlagsOnly bool
	// LookupEnv reads the environment. It is os.LookupEnv when nil.
	LookupEnv func(key string) (string, bool)
}

// LoadConfig merges defaults < config file < environment < opt.Flags
// through ConfigPartial.Merge. An absent config file is no error. It
// returns a warning wrapping ErrUnknownKey for each key of the file that
// names no field.
func LoadConfig(opt LoadConfigOption) (Config, []error, error) {
	lookup := opt.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}

	path, err := configPath(opt.Path, lookup)
	if err != nil {
		return Config{}, nil, err
	}

	file, warnings, err := readConfigFile(path)
	if err != nil {
		return Config{}, nil, err
	}

	env, err := readConfigEnv(lookup)
	if err != nil {
		return Config{}, nil, err
	}

	if err := checkFlagLists(opt.Flags); err != nil {
		return Config{}, nil, err
	}

	if err := checkStoreLocationFlags(opt.Flags); err != nil {
		return Config{}, nil, err
	}

	if opt.StoreFlagsOnly {
		file.Store, env.Store = und.Undefined[StoreConfigPartial](), und.Undefined[StoreConfigPartial]()
	}

	var base ConfigPartial
	base.FromValue(DefaultConfig())

	cfg := base.Merge(file).Merge(env).Merge(opt.Flags).ToValue()

	// The unknown keys are reported as warnings above; the resolved config
	// does not carry them on.
	cfg.Unknown, cfg.Store.Unknown, cfg.Store.S3.Unknown = nil, nil, nil
	cfg.Staged.Unknown = nil
	cfg.Serve.Unknown, cfg.Podman.Unknown = nil, nil
	cfg.Copy.Unknown, cfg.Copy.Src.Unknown, cfg.Copy.Src.S3.Unknown = nil, nil, nil
	cfg.Copy.Dest.Unknown, cfg.Copy.Dest.S3.Unknown = nil, nil
	cfg.Skopeo.Unknown = nil
	cfg.Gpg.Unknown, cfg.Gpg.Sign.Unknown, cfg.Gpg.Verify.Unknown = nil, nil, nil
	cfg.Oras.Unknown, cfg.Ssh.Unknown, cfg.Scp.Unknown = nil, nil, nil

	return cfg, warnings, nil
}

// Validate reports a config the program cannot run with. LoadConfig already
// turns unknown keys into warnings, so Validate does not repeat them. The
// requirements of each subcommand, such as a store location for serve, are
// checked by that subcommand.
func (c Config) Validate() error {
	return nil
}

// checkFlagLists refuses a list flag that is set but names no item. Such a
// value would replace the list of a lower layer, and an empty fingerprint
// list widens the trust of gpg verify to every key of the key file.
func checkFlagLists(flags ConfigPartial) error {
	fingerprints := flags.Gpg.Value().Verify.Value().Fingerprints
	if fingerprints.IsUndefined() {
		return nil
	}

	for _, f := range fingerprints.Value() {
		if strings.TrimSpace(f) != "" {
			return nil
		}
	}

	return errors.New(
		"--fingerprint: the value names no fingerprint: leave the flag out to keep " +
			"the fingerprints of the config file and the environment",
	)
}

// checkStoreLocationFlags refuses a store location flag that is set to the
// empty string. An unset shell variable in --dir "$STORE" gives such a
// value, and the empty location would select the store of a lower layer or
// the staged store without a word.
func checkStoreLocationFlags(flags ConfigPartial) error {
	copyFlags := flags.Copy.Value()

	for _, section := range []struct {
		flags storeFlags
		store StoreConfigPartial
	}{
		{"", flags.Store.Value()},
		{"src-", copyFlags.Src.Value()},
		{"dest-", copyFlags.Dest.Value()},
	} {
		for _, location := range []struct {
			name  string
			value und.Und[string]
		}{
			{"dir", section.store.Dir},
			{"tar", section.store.Tar},
			{"url", section.store.Url},
			{"s3-bucket", section.store.S3.Value().Bucket},
			{"ssh", section.store.Ssh},
		} {
			if location.value.IsDefined() && location.value.Value() == "" {
				return fmt.Errorf(
					"%s: the value is empty: give a store location or leave the flag out",
					section.flags.flag(location.name),
				)
			}
		}
	}

	return nil
}

func unknownKeys(path string, p ConfigPartial) []error {
	paths := unknownkey.Paths(p.Unknown)
	paths = append(paths, storeUnknownKeys(p.Store.Value(), "store")...)
	paths = append(paths, unknownkey.Paths(p.Staged.Value().Unknown, "staged")...)
	paths = append(paths, unknownkey.Paths(p.Serve.Value().Unknown, "serve")...)
	paths = append(paths, unknownkey.Paths(p.Podman.Value().Unknown, "podman")...)

	paths = append(paths, unknownkey.Paths(p.Copy.Value().Unknown, "copy")...)
	paths = append(paths, storeUnknownKeys(p.Copy.Value().Src.Value(), "copy", "src")...)
	paths = append(paths, storeUnknownKeys(p.Copy.Value().Dest.Value(), "copy", "dest")...)
	paths = append(paths, unknownkey.Paths(p.Skopeo.Value().Unknown, "skopeo")...)
	paths = append(paths, unknownkey.Paths(p.Gpg.Value().Unknown, "gpg")...)
	paths = append(paths, unknownkey.Paths(p.Gpg.Value().Sign.Value().Unknown, "gpg", "sign")...)
	paths = append(
		paths,
		unknownkey.Paths(p.Gpg.Value().Verify.Value().Unknown, "gpg", "verify")...)
	paths = append(paths, unknownkey.Paths(p.Oras.Value().Unknown, "oras")...)
	paths = append(paths, unknownkey.Paths(p.Ssh.Value().Unknown, "ssh")...)
	paths = append(paths, unknownkey.Paths(p.Scp.Value().Unknown, "scp")...)

	warnings := make([]error, 0, len(paths))
	for _, k := range paths {
		warnings = append(
			warnings,
			fmt.Errorf("%w: %s: %s", ErrUnknownKey, path, strings.Join(k, ".")),
		)
	}

	return warnings
}

// storeUnknownKeys returns the unknown keys of a store section below prefix,
// those of its s3 section included.
func storeUnknownKeys(p StoreConfigPartial, prefix ...string) [][]string {
	paths := unknownkey.Paths(p.Unknown, prefix...)

	return append(
		paths,
		unknownkey.Paths(p.S3.Value().Unknown, append(slices.Clip(prefix), "s3")...)...)
}

// configPath resolves the config file: flagPath, else $OCI_DISTPROXY_CONF,
// else the first of config.yaml, config.yml and config.json present under
// os.UserConfigDir()/oci-distproxy. YAML wins, and only one file is ever
// read.
func configPath(flagPath string, lookup func(string) (string, bool)) (string, error) {
	if flagPath != "" {
		return flagPath, nil
	}

	if p, ok := lookup(EnvConfigPath); ok && p != "" {
		return p, nil
	}

	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}

	base := filepath.Join(dir, defaultConfigDir)
	for _, name := range []string{"config.yaml", "config.yml", "config.json"} {
		p := filepath.Join(base, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}

	return filepath.Join(base, "config.json"), nil
}
