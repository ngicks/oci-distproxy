package distproxy

// CopyConfig names the two sides of skopeo copy and oras cp. Each side is a
// store or a real remote registry.
type CopyConfig struct {
	// Src locates the source store.
	Src StoreConfig `json:"src" yaml:"src" envPrefix:"SRC_"`
	// Dest locates the destination store.
	Dest StoreConfig `json:"dest" yaml:"dest" envPrefix:"DEST_"`
	// SrcRemote marks the source as a real remote registry.
	// No store is served for it.
	//
	//kama:partial:flag name="src-remote", usage="the source is a real remote registry"
	SrcRemote bool `json:"src_remote" yaml:"src_remote" env:"SRC_REMOTE"`
	// DestRemote marks the destination as a real remote registry.
	// No store is served for it.
	//
	//kama:partial:flag name="dest-remote", usage="the destination is a real remote registry"
	DestRemote bool `json:"dest_remote" yaml:"dest_remote" env:"DEST_REMOTE"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// SkopeoConfig configures the skopeo wrapper.
type SkopeoConfig struct {
	// Bin is the skopeo executable, a name looked up in PATH or a path.
	//
	//kama:partial:flag name="skopeo-bin", usage="skopeo executable"
	Bin string `json:"bin" yaml:"bin" env:"BIN"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}
