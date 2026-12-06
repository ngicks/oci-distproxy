package distproxy

import (
	"context"
	"errors"
	"fmt"
	"os"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// gpgSigner signs each manifest of an image that has no accepted signature
// of its key for the ref yet.
type gpgSigner struct {
	key            string
	passphraseFile string
}

// newGpgSigner refuses a config gpg sign cannot run with.
func newGpgSigner(cfg Config) (gpgSigner, error) {
	if cfg.Serve.ReadOnly {
		return gpgSigner{}, errors.New(
			"serve.read_only is set: gpg sign stores the signatures in the store",
		)
	}

	if err := cfg.Store.checkWritable(
		"", "gpg sign stores the signatures in the store", "sign in it",
	); err != nil {
		return gpgSigner{}, err
	}

	// A writable session would create a missing store directory, and every
	// ref would then fail on an empty store.
	if cfg.Store.Dir != "" {
		if _, err := os.Stat(cfg.Store.Dir); errors.Is(err, os.ErrNotExist) {
			return gpgSigner{}, fmt.Errorf("store directory %q does not exist", cfg.Store.Dir)
		}
	}

	if cfg.Gpg.Sign.Key == "" {
		return gpgSigner{}, errors.New(
			"no signing key: set --key, gpg.sign.key or " + EnvPrefix +
				"GPG_SIGN_KEY to the full fingerprint of a key of the GnuPG keyring",
		)
	}

	key, err := normalizeFingerprint(cfg.Gpg.Sign.Key)
	if err != nil {
		return gpgSigner{}, fmt.Errorf("--key: %w", err)
	}

	if cfg.Gpg.Sign.PassphraseFile != "" {
		if err := checkFile("--passphrase-file", cfg.Gpg.Sign.PassphraseFile); err != nil {
			return gpgSigner{}, err
		}
	}

	return gpgSigner{key: key, passphraseFile: cfg.Gpg.Sign.PassphraseFile}, nil
}

func (s gpgSigner) do(
	ctx context.Context,
	c storeClient,
	sk *gpgSkopeo,
	img gpgImage,
) (gpgResult, error) {
	manifests, err := c.manifestsOf(ctx, img.read)
	if err != nil {
		return gpgResult{failures: []gpgFailure{{reason: err.Error()}}}, nil
	}

	var res gpgResult

	for _, m := range manifests {
		if ctx.Err() != nil {
			return failAt(res, m.desc, "interrupted"), nil
		}

		file, err := sk.writeManifest(m)
		if err != nil {
			return gpgResult{}, err
		}

		descs, err := c.signatures(ctx, m.desc.Digest)
		if err != nil {
			return failAt(res, m.desc, err.Error()), nil
		}

		signed, reason, err := s.signed(ctx, c, sk, m, descs, file, img.identity)
		if err != nil {
			return gpgResult{}, err
		}

		if signed {
			res.already++
			continue
		}

		// A skip check that ctx cut short reads as not signed. No skopeo
		// starts after ctx ended.
		if ctx.Err() != nil {
			return failAt(res, m.desc, "interrupted"), nil
		}

		// A skip check without a verdict may have missed an accepted
		// signature, and a sign would add a duplicate.
		if reason != "" {
			return failAt(res, m.desc, reason), nil
		}

		// A new artifact would fail every later verify and sign of m.
		if len(descs) >= maxGpgSignatures {
			return failAt(res, m.desc, fmt.Sprintf(
				"the manifest holds the limit of %d signature artifacts and takes no more",
				maxGpgSignatures)), nil
		}

		sig, reason, err := sk.sign(ctx, file, img.identity, s.key, s.passphraseFile)
		if err != nil {
			return gpgResult{}, err
		}

		if reason != "" {
			return failAt(res, m.desc, reason), nil
		}

		if err := s.push(ctx, c, m.desc, sig, img.identity); err != nil {
			return failAt(res, m.desc, "store the signature: "+err.Error()), nil
		}

		res.done++
	}

	return res, nil
}

// signed reports whether one of the signatures descs of m is accepted for
// identity and the key. A signature that cannot be read counts as not
// accepted: a new one is added beside it. A reason that is not empty tells
// why the check has no verdict.
func (s gpgSigner) signed(
	ctx context.Context,
	c storeClient,
	sk *gpgSkopeo,
	m gpgManifest,
	descs []ocispec.Descriptor,
	file, identity string,
) (signed bool, reason string, err error) {
	for _, desc := range descs {
		if ctx.Err() != nil {
			return false, "", nil
		}

		sig, err := c.signature(ctx, desc, m.desc.Digest)
		if err != nil {
			continue
		}

		end, err := sk.verify(ctx, file, identity, gpgTrust{fingerprints: s.key}, sig)
		if err != nil {
			return false, "", err
		}

		switch {
		case end.reason == "":
			return true, "", nil
		case end.killed:
			return false, "check the present signatures: " + end.reason, nil
		}
	}

	return false, "", nil
}

// push stores sig as a referrer of subject: the empty config blob, the
// signature blob and the artifact manifest by digest.
func (s gpgSigner) push(
	ctx context.Context,
	c storeClient,
	subject ocispec.Descriptor,
	sig []byte,
	identity string,
) error {
	body, err := signatureArtifact(subject, sig, identity, s.key)
	if err != nil {
		return err
	}

	for _, blob := range [][]byte{ocispec.DescriptorEmptyJSON.Data, sig} {
		if err := c.pushBlob(ctx, blob); err != nil {
			return err
		}
	}

	return c.pushManifest(ctx, ocispec.MediaTypeImageManifest, body)
}

// failAt returns res failed at the manifest desc for reason.
func failAt(res gpgResult, desc ocispec.Descriptor, reason string) gpgResult {
	res.failures = append(res.failures, gpgFailure{digest: desc.Digest, reason: reason})
	return res
}
