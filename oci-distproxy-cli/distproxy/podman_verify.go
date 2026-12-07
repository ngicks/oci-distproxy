package distproxy

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// pullPolicy checks the verify settings of cfg and options, the podman pull
// options of the user, and returns the content of the policy.json that
// makes podman require a signature of a key of the key file on every image.
//
// The policy replaces the policy of the user for the run. Its default
// requirement rejects every image. Its docker transport requires signedBy
// with the key file for every registry. podman therefore pulls no unsigned
// image.
func pullPolicy(cfg Config, options []string) ([]byte, error) {
	keyFile, err := checkPullVerify(cfg, options)
	if err != nil {
		return nil, err
	}

	policy, err := json.Marshal(podmanPolicy{
		Default: []policyRequirement{{Type: "reject"}},
		Transports: map[string]policyScopes{
			"docker": {
				// The empty scope applies to every image of the transport
				// that no more specific scope names.
				"": {{Type: "signedBy", KeyType: "GPGKeys", KeyPath: keyFile}},
			},
		},
	}, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("--verify: encode policy.json: %w", err)
	}

	return policy, nil
}

// podmanPolicy is a policy.json of containers-policy.json(5).
type podmanPolicy struct {
	Default    []policyRequirement     `json:"default"`
	Transports map[string]policyScopes `json:"transports"`
}

// policyScopes maps a scope of a transport to its requirements.
type policyScopes map[string][]policyRequirement

type policyRequirement struct {
	Type    string `json:"type"`
	KeyType string `json:"keyType,omitzero"`
	KeyPath string `json:"keyPath,omitzero"`
}

// verifyKeyFileFlags names the settings of the key file in messages.
const verifyKeyFileFlags = "--key-file, gpg.verify.key_file or " + EnvPrefix + "GPG_VERIFY_KEY_FILE"

// checkPullVerify refuses settings that --verify cannot honour. It returns
// the absolute path of the key file. podman resolves a relative keyPath
// against its own working directory. The policy therefore names an absolute
// path.
func checkPullVerify(cfg Config, options []string) (string, error) {
	verify := cfg.Gpg.Verify

	if verify.KeyFile == "" {
		return "", errors.New(
			"--verify needs a file of trusted public keys: give " + verifyKeyFileFlags,
		)
	}

	if len(verify.Fingerprints) > 0 {
		return "", errors.New(
			"--verify trusts every key of the key file, and fingerprints are configured " +
				"(--fingerprint, gpg.verify.fingerprints or " + EnvPrefix +
				"GPG_VERIFY_FINGERPRINTS): a podman policy cannot pin fingerprints. " +
				"Use oci-distproxy gpg verify for a check against pinned fingerprints, " +
				"or give a key file that holds only the trusted keys",
		)
	}

	if slices.ContainsFunc(options, isSignaturePolicyOption) {
		return "", errors.New(
			"--verify gives podman its own policy, and --signature-policy follows --: " +
				"drop one of them",
		)
	}

	keyFile, err := filepath.Abs(verify.KeyFile)
	if err != nil {
		return "", fmt.Errorf("--verify: key file %q: %w", verify.KeyFile, err)
	}

	if err := checkReadableFile(keyFile); err != nil {
		return "", fmt.Errorf("--verify: key file of %s: %w", verifyKeyFileFlags, err)
	}

	return keyFile, nil
}

// checkReadableFile refuses a path that is no regular file this process can
// open for reading.
func checkReadableFile(name string) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", name)
	}

	f, err := os.Open(name)
	if err != nil {
		return err
	}

	return f.Close()
}

// isSignaturePolicyOption reports whether option is --signature-policy with
// or without its value. podman has no short form of it.
func isSignaturePolicyOption(option string) bool {
	return option == "--signature-policy" || strings.HasPrefix(option, "--signature-policy=")
}
