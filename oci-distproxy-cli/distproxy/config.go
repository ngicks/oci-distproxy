package distproxy

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/ngicks/kama/kamalib/pkg/fileloader"
	"github.com/ngicks/kama/kamalib/pkg/unknownkey"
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
	// Serve configures serve.
	Serve ServeConfig `json:"serve" yaml:"serve" envPrefix:"SERVE_"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// StoreConfig locates the store and names its layout. Exactly one of Dir,
// Tar and Url locates the store.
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
	// The store is served read-only.
	//
	//kama:partial:flag name="url", usage="base url of a flat store on an http file server, read-only"
	Url string `json:"url" yaml:"url" env:"URL"`
	// Layout is the store layout: registry, modified-oci or flat.
	//
	//kama:partial:flag name="layout", usage="store layout: registry, modified-oci or flat"
	Layout string `json:"layout" yaml:"layout" env:"LAYOUT"`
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

	var base ConfigPartial
	base.FromValue(DefaultConfig())

	cfg := base.Merge(file).Merge(env).Merge(opt.Flags).ToValue()

	// The unknown keys are reported as warnings above; the resolved config
	// does not carry them on.
	cfg.Unknown, cfg.Store.Unknown, cfg.Serve.Unknown = nil, nil, nil

	return cfg, warnings, nil
}

// Validate reports a config the program cannot run with. LoadConfig already
// turns unknown keys into warnings, so Validate does not repeat them. The
// requirements of each subcommand, such as a store location for serve, are
// checked by that subcommand.
func (c Config) Validate() error {
	return nil
}

func unknownKeys(path string, p ConfigPartial) []error {
	paths := unknownkey.Paths(p.Unknown)
	paths = append(paths, unknownkey.Paths(p.Store.Value().Unknown, "store")...)
	paths = append(paths, unknownkey.Paths(p.Serve.Value().Unknown, "serve")...)

	warnings := make([]error, 0, len(paths))
	for _, k := range paths {
		warnings = append(
			warnings,
			fmt.Errorf("%w: %s: %s", ErrUnknownKey, path, strings.Join(k, ".")),
		)
	}

	return warnings
}

// readConfigFile decodes the file at path into a fresh ConfigPartial and
// returns a warning for each key that names no field. Every format is
// decoded into plain values first and then into the partial with
// encoding/json/v2. The json tags name the keys of each format. An absent
// file gives the zero partial.
//
// A null value counts as absent and keeps the lower layer. A YAML key without
// a value is null, as is a section whose keys are all commented out. The
// recursive merge of ConfigPartial replaces a section with a null one, which
// would drop the defaults of the whole section.
func readConfigFile(path string) (ConfigPartial, []error, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return ConfigPartial{}, nil, nil
	}

	dir, file := filepath.Split(path)
	if dir == "" {
		dir = "."
	}

	var raw any
	if err := fileloader.LoadFile(os.DirFS(dir), file, &raw); err != nil {
		return ConfigPartial{}, nil, fmt.Errorf("read config: %w", err)
	}

	// The unknown keys are read from the file as written, so that a
	// misspelled key without a value is warned about too.
	withNulls, err := decodeConfigPartial(raw)
	if err != nil {
		return ConfigPartial{}, nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	p, err := decodeConfigPartial(dropNulls(raw))
	if err != nil {
		return ConfigPartial{}, nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	return p, unknownKeys(path, withNulls), nil
}

func decodeConfigPartial(raw any) (ConfigPartial, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return ConfigPartial{}, err
	}

	var p ConfigPartial
	if err := json.Unmarshal(b, &p); err != nil {
		return ConfigPartial{}, err
	}

	return p, nil
}

// dropNulls returns v without the null members of its objects, at every
// depth. It writes to no map of v.
func dropNulls(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}

	out := make(map[string]any, len(m))

	for k, e := range m {
		if e != nil {
			out[k] = dropNulls(e)
		}
	}

	return out
}

// readConfigEnv builds the environment layer. It walks the env and envPrefix
// tags of Config, collects the present variables under their json keys and
// decodes them into a ConfigPartial. The layer goes through the decoder of
// the file.
func readConfigEnv(lookup func(string) (string, bool)) (ConfigPartial, error) {
	values, err := envValues(reflect.TypeFor[Config](), EnvPrefix, lookup)
	if err != nil {
		return ConfigPartial{}, err
	}

	return decodeConfigPartial(values)
}

func envValues(
	t reflect.Type,
	prefix string,
	lookup func(string) (string, bool),
) (map[string]any, error) {
	out := map[string]any{}

	for f := range t.Fields() {
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")

		if sub, ok := f.Tag.Lookup("envPrefix"); ok {
			values, err := envValues(f.Type, prefix+sub, lookup)
			if err != nil {
				return nil, err
			}

			if len(values) > 0 {
				out[key] = values
			}

			continue
		}

		name, ok := f.Tag.Lookup("env")
		if !ok {
			continue
		}

		v, ok := lookup(prefix + name)
		if !ok {
			continue
		}

		switch f.Type.Kind() {
		case reflect.String:
			out[key] = v
		case reflect.Bool:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("%s%s: %w", prefix, name, err)
			}

			out[key] = b
		default:
			return nil, fmt.Errorf("%s%s: no parser for %s", prefix, name, f.Type)
		}
	}

	return out, nil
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
