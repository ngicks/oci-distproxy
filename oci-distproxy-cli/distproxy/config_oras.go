package distproxy

// OrasConfig configures the oras wrapper.
type OrasConfig struct {
	// Bin is the oras executable, a name looked up in PATH or a path.
	//
	//kama:partial:flag name="oras-bin", usage="oras executable"
	Bin string `json:"bin" yaml:"bin" env:"BIN"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}
