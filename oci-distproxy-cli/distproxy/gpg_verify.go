package distproxy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// gpgVerifier checks that each manifest of an image has a signature that
// skopeo accepts for the ref and the trusted keys.
type gpgVerifier struct {
	trust gpgTrust
}

// newGpgVerifier refuses a config gpg verify cannot run with.
func newGpgVerifier(cfg Config) (gpgVerifier, error) {
	fingerprints := make([]string, 0, len(cfg.Gpg.Verify.Fingerprints))

	for _, f := range cfg.Gpg.Verify.Fingerprints {
		n, err := normalizeFingerprint(f)
		if err != nil {
			return gpgVerifier{}, fmt.Errorf("--fingerprint: %w", err)
		}

		fingerprints = append(fingerprints, n)
	}

	trust := gpgTrust{
		keyFile:      cfg.Gpg.Verify.KeyFile,
		fingerprints: strings.Join(fingerprints, ","),
	}

	switch {
	case trust.keyFile == "" && len(fingerprints) == 0:
		return gpgVerifier{}, errors.New(
			"no trusted key: set --key-file or gpg.verify.key_file to a file of trusted " +
				"public keys, --fingerprint or gpg.verify.fingerprints to fingerprints of " +
				"keys of the GnuPG keyring, or both",
		)
	case trust.keyFile == "":
	case len(fingerprints) == 0:
		// Every key of the file is trusted: the user named the file.
		trust.fingerprints = "any"

		fallthrough
	default:
		if err := checkFile("--key-file", trust.keyFile); err != nil {
			return gpgVerifier{}, err
		}
	}

	return gpgVerifier{trust: trust}, nil
}

func (v gpgVerifier) do(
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

		reasons, err := v.verify(ctx, c, sk, m, img.identity)
		if err != nil {
			return gpgResult{}, err
		}

		if len(reasons) == 0 {
			res.done++
			continue
		}

		for _, r := range reasons {
			res = failAt(res, m.desc, r)
		}
	}

	return res, nil
}

// verify returns why m fails, or nothing when m passes. m passes when skopeo
// accepts one of its signatures and every signature artifact reads cleanly.
//
// A signature that skopeo rejects, such as one of another key, does not fail
// m by itself, because a manifest may carry signatures of several keys. A
// referrer list or a signature that cannot be read fails m even when another
// signature is accepted: verification fails closed on a store that does not
// serve what it lists.
func (v gpgVerifier) verify(
	ctx context.Context,
	c storeClient,
	sk *gpgSkopeo,
	m gpgManifest,
	identity string,
) ([]string, error) {
	descs, err := c.signatures(ctx, m.desc.Digest)
	if err != nil {
		return []string{err.Error()}, nil
	}

	if len(descs) == 0 {
		return []string{"no signature"}, nil
	}

	file, err := sk.writeManifest(m)
	if err != nil {
		return nil, err
	}

	var (
		accepted bool
		broken   []string
		rejected []string
	)

	for _, desc := range descs {
		if ctx.Err() != nil {
			return []string{"interrupted"}, nil
		}

		sig, err := c.signature(ctx, desc, m.desc.Digest)
		if err != nil {
			broken = append(broken, err.Error())
			continue
		}

		end, err := sk.verify(ctx, file, identity, v.trust, sig)
		if err != nil {
			return nil, err
		}

		// A check that ctx cut short or a signal ended gives no verdict. It
		// fails m even beside an accepted signature, so that an interrupted
		// run never reports m verified on a check that did not finish.
		switch {
		case end.reason == "":
			accepted = true
		case ctx.Err() != nil:
			return []string{"interrupted"}, nil
		case end.killed:
			return []string{end.reason}, nil
		case !slices.Contains(rejected, end.reason):
			rejected = append(rejected, end.reason)
		}
	}

	switch {
	case len(broken) > 0:
		return broken, nil
	case accepted:
		return nil, nil
	default:
		return rejected, nil
	}
}
