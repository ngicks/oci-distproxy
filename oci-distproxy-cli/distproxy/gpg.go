package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/distribution/reference"
)

// GpgRun is one run of GpgSign or GpgVerify.
type GpgRun struct {
	// Refs are the images, each by full name with an optional tag or digest.
	// A ref without tag and digest names :latest.
	Refs []string
	// Stdin passes to skopeo standalone-sign, so that a terminal pinentry
	// can ask for the passphrase. An *os.File passes as it is.
	Stdin io.Reader
	// Stderr receives the report and the warnings of the server.
	Stderr io.Writer
}

// GpgSign signs the images of run.Refs in the store of cfg.Store with the
// key cfg.Gpg.Sign.Key of the GnuPG keyring and stores each signature in the
// store as a referrer of the signed manifest. It returns the exit code of
// the run.
//
// For an image index or a docker manifest list, GpgSign signs the index and
// every manifest reachable from it, through nested indexes too. Each
// signature is a simple signing signature that skopeo standalone-sign
// creates. It names the ref in its normalised full form with the real
// registry host, such as docker.io/library/busybox:1.37.0 or
// registry.corp:5000/team/app:v1. A digest ref is signed under that digest
// ref. A manifest that already has a signature that skopeo
// standalone-verify accepts for the same ref and key is not signed again.
//
// cfg.Gpg.Sign.PassphraseFile passes to skopeo by its path. GpgSign never
// reads it and never writes to the GnuPG home.
//
// GpgSign opens no listener. It reads and writes the store in process, and
// skopeo works on files of a private temporary directory. A manifest or a
// page of the referrers API above 4 MiB, or an image that reaches more than
// 256 manifests, fails the ref. A manifest with more than 64 signature
// artifacts fails, and GpgSign adds no artifact to a manifest that holds 64.
// A skopeo run that a signal ended gives no verdict and fails its manifest,
// so that a skip check cut short never leads to a second signature.
//
// GpgSign writes one line per ref and a summary to run.Stderr. A ref that
// fails does not stop the run. GpgSign returns 1 when a ref failed and 0
// otherwise. When ctx ends, no further ref starts, and the error wraps the
// cause of ctx. Any other error reports a failure of the wrapper, such as a
// refused command, a skopeo executable that is not found or a store that
// does not open. A refused command starts nothing.
func GpgSign(ctx context.Context, cfg Config, run GpgRun) (exitCode int, err error) {
	s, err := newGpgSigner(cfg)
	if err != nil {
		return 0, fmt.Errorf("gpg sign: %w", err)
	}

	return runGpg(ctx, cfg, run, gpgSignCommand, false, s, gpgPlan{})
}

// GpgVerify checks the images of run.Refs in the store of cfg.Store against
// the signatures stored as their referrers and returns the exit code of the
// run.
//
// Trust comes from cfg.Gpg.Verify only. With KeyFile, skopeo reads the
// trusted public keys from that file, and Fingerprints narrows them when
// set. Without KeyFile, Fingerprints names trusted keys of the GnuPG keyring.
// The store never supplies a trusted key.
//
// With KeyFile and no Fingerprints, every key of the file is trusted.
// LoadConfig refuses an empty fingerprint list from the environment or the
// flags, so that such a list cannot erase the fingerprints of the config
// file.
//
// A manifest passes when skopeo standalone-verify accepts one of its
// signatures for the ref. A ref passes when its manifest passes and, for an
// index, every manifest reachable from it passes, through nested indexes
// too. A signature artifact that cannot be read, or whose blob is larger
// than the limit or does not match its descriptor, fails the manifest.
//
// The store is opened read-only and without a listener. GpgVerify writes
// the result of each ref and a summary to run.Stderr, and returns 0 when
// every ref passed and 1 otherwise. The limits and the errors are those of
// GpgSign.
func GpgVerify(ctx context.Context, cfg Config, run GpgRun) (exitCode int, err error) {
	v, err := newGpgVerifier(cfg)
	if err != nil {
		return 0, fmt.Errorf("gpg verify: %w", err)
	}

	return runGpg(ctx, cfg, run, gpgVerifyCommand, true, v, gpgPlan{})
}

const (
	gpgSignCommand   = "gpg sign"
	gpgVerifyCommand = "gpg verify"
)

// gpgWorker signs or verifies one image.
type gpgWorker interface {
	// do handles img with the store client c and the skopeo runner sk. It
	// returns the result of img. The error reports a failure of the wrapper.
	do(ctx context.Context, c storeClient, sk *gpgSkopeo, img gpgImage) (gpgResult, error)
}

// gpgPlan is what tests vary of a gpg run.
type gpgPlan struct {
	// skopeo is the plan of the skopeo runs.
	skopeo skopeoPlan
	// started, when not nil, gets the session once it serves.
	started func(sess *Session)
}

// runGpg parses the refs, finds skopeo, opens the store and runs w on every
// image.
func runGpg(
	ctx context.Context,
	cfg Config,
	run GpgRun,
	command string,
	readOnly bool,
	w gpgWorker,
	plan gpgPlan,
) (exitCode int, err error) {
	stderr := run.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	if _, err := cfg.Store.validate(""); err != nil {
		return 0, fmt.Errorf("%s: %w", command, err)
	}

	images, err := parseGpgImages(run.Refs)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", command, err)
	}

	bin, err := lookSkopeo(cfg.Skopeo.Bin)
	if err != nil {
		return 0, err
	}

	if ctx.Err() != nil {
		return 0, fmt.Errorf("%s: %w", command, context.Cause(ctx))
	}

	// skopeo reads the manifests and writes the signatures in the private
	// directory and needs no address, and the wrapper reads the store in
	// process. A listener would expose the store to every local process and
	// user for nothing. The session keeps the
	// store open until runGpg returns, also after ctx ended, so that the
	// image in work finishes its report. StartSession still gets ctx, so
	// that an interrupt ends a wait for the lock of the store directory.
	sess, err := StartSession(
		ctx, cfg,
		SessionOption{ReadOnly: readOnly, NoListen: true, Stderr: stderr, detached: true},
	)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", command, err)
	}

	defer func() {
		if cerr := sess.closeAfter(ctx); cerr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", command, cerr))
		}
	}()

	if plan.started != nil {
		plan.started(sess)
	}

	sk, err := newGpgSkopeo(bin, run.Stdin, plan.skopeo)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", command, err)
	}

	defer func() {
		if cerr := sk.close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", command, cerr))
		}
	}()

	report := gpgReport{w: stderr, command: command, total: len(images)}

	for _, img := range images {
		if ctx.Err() != nil {
			break
		}

		res, err := w.do(ctx, storeClient{h: sess.Handler(), repo: img.stored}, sk, img)
		if err != nil {
			report.add(img.given, gpgResult{failures: []gpgFailure{{reason: err.Error()}}})
			report.summary()

			return 0, fmt.Errorf("%s: %s: %w", command, img.given, err)
		}

		report.add(img.given, res)
	}

	report.summary()

	if ctx.Err() != nil {
		return 0, fmt.Errorf("%s: %w", command, context.Cause(ctx))
	}

	if report.failed > 0 {
		return 1, nil
	}

	return 0, nil
}

// gpgImage is an image ref of gpg sign or gpg verify.
type gpgImage struct {
	// given is the ref as the report names it.
	given string
	// identity is the ref a signature names: the normalised full form with
	// the real registry host and :latest added to a ref without tag and
	// digest. skopeo compares it exactly, so docker.io/library/busybox and
	// docker.io/library/busybox:latest would be different identities.
	identity string
	// stored is the repository as the store holds it, below the alias of a
	// registry host with a port.
	stored string
	// read is the tag or the digest that names the manifest in the store.
	read string
}

func newGpgImage(r imageRef) gpgImage {
	named := reference.TagNameOnly(r.named)

	var read string

	if d, ok := named.(reference.Digested); ok {
		read = d.Digest().String()
	} else {
		read = named.(reference.Tagged).Tag()
	}

	return gpgImage{given: r.given, identity: named.String(), stored: r.stored, read: read}
}

// parseGpgImages parses every ref. Every ref that does not parse is named in
// the error.
func parseGpgImages(refs []string) ([]gpgImage, error) {
	if len(refs) == 0 {
		return nil, fmt.Errorf("no image ref: give image refs by full name, such as %s",
			fullNameExample)
	}

	var (
		images []gpgImage
		errs   []error
	)

	for _, ref := range refs {
		r, err := parseImageRef(ref)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		images = append(images, newGpgImage(r))
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return images, nil
}

// normalizeFingerprint returns fpr as skopeo takes it: upper case, without
// spaces and without a leading 0x. A key id or anything but a full v4 or v5
// fingerprint is refused, because a short id may name another key.
func normalizeFingerprint(fpr string) (string, error) {
	f := strings.ToUpper(strings.Join(strings.Fields(fpr), ""))
	f = strings.TrimPrefix(f, "0X")

	if (len(f) != 40 && len(f) != 64) || strings.Trim(f, "0123456789ABCDEF") != "" {
		return "", fmt.Errorf(
			"%q is no full key fingerprint: give the 40 or 64 hex digits "+
				"that gpg --fingerprint shows", fpr,
		)
	}

	return f, nil
}

// checkFile refuses a path that does not name an existing file. setting
// names the setting in the error.
func checkFile(setting, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s: %w", setting, err)
	}

	if info.IsDir() {
		return fmt.Errorf("%s: %q is a directory", setting, path)
	}

	return nil
}
