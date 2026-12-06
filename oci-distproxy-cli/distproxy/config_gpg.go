package distproxy

// GpgConfig configures gpg sign and gpg verify.
type GpgConfig struct {
	// Sign configures gpg sign.
	Sign GpgSignConfig `json:"sign" yaml:"sign" envPrefix:"SIGN_"`
	// Verify configures gpg verify.
	Verify GpgVerifyConfig `json:"verify" yaml:"verify" envPrefix:"VERIFY_"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// GpgSignConfig configures gpg sign.
type GpgSignConfig struct {
	// Key is the full fingerprint of the signing key in the GnuPG keyring.
	//
	//kama:partial:flag name="key", usage="full fingerprint of the signing key in the GnuPG keyring"
	Key string `json:"key" yaml:"key" env:"KEY"`
	// PassphraseFile is the path of the passphrase file of the signing key.
	// skopeo reads the file. oci-distproxy passes only the path.
	//
	//kama:partial:flag name="passphrase-file"
	//kama:partial:flag usage="file that holds the passphrase of the signing key"
	PassphraseFile string `json:"passphrase_file" yaml:"passphrase_file" env:"PASSPHRASE_FILE"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}

// GpgVerifyConfig configures gpg verify.
type GpgVerifyConfig struct {
	// KeyFile is the path of the file that holds the trusted public keys.
	//
	//kama:partial:flag name="key-file", usage="file that holds the trusted public keys"
	KeyFile string `json:"key_file" yaml:"key_file" env:"KEY_FILE"`
	// Fingerprints are the full fingerprints of the trusted keys.
	// With KeyFile and no fingerprints, every key of the file is trusted.
	//
	//kama:partial:flag name="fingerprint"
	//kama:partial:flag usage="full fingerprint of a trusted key, repeatable or comma separated"
	Fingerprints []string `json:"fingerprints" yaml:"fingerprints" env:"FINGERPRINTS"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}
