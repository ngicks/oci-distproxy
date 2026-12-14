package distproxy

// SshConfig configures the ssh command that carries an --ssh store.
type SshConfig struct {
	// Bin is the ssh executable, a name looked up in PATH or a path.
	//
	//kama:partial:flag name="ssh-bin", usage="ssh executable of an --ssh store"
	Bin string `json:"bin" yaml:"bin" env:"BIN"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// ScpConfig configures the far node of an --ssh store.
type ScpConfig struct {
	// RemoteBin is the oci-distproxy executable on the far node.
	// It is a name looked up in the PATH of the far login shell, or a path.
	//
	//kama:partial:flag name="remote-bin"
	//kama:partial:flag usage="oci-distproxy executable on the far node of an --ssh store"
	RemoteBin string `json:"remote_bin" yaml:"remote_bin" env:"REMOTE_BIN"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}
