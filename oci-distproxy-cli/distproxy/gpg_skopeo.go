package distproxy

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// gpgSkopeo runs skopeo standalone-sign and skopeo standalone-verify on
// files of a private temporary directory.
type gpgSkopeo struct {
	// child holds everything of a skopeo run but its arguments and streams.
	child childProcess
	// stdin passes to standalone-sign only, which may ask for a passphrase.
	stdin io.Reader
	// dir is private to this run and removed by close.
	dir string
	// n numbers the signature files.
	n int
}

func newGpgSkopeo(bin string, stdin io.Reader, plan skopeoPlan) (*gpgSkopeo, error) {
	// MkdirTemp creates the directory with mode 0700, so no other user reads
	// the manifests and the signatures.
	dir, err := os.MkdirTemp("", "oci-distproxy-gpg-")
	if err != nil {
		return nil, err
	}

	return &gpgSkopeo{
		child: childProcess{
			name:      "skopeo",
			bin:       bin,
			termGrace: cmp.Or(plan.termGrace, skopeoTermGrace),
			killGrace: cmp.Or(plan.killGrace, skopeoKillGrace),
		},
		stdin: stdin,
		dir:   dir,
	}, nil
}

func (s *gpgSkopeo) close() error {
	return os.RemoveAll(s.dir)
}

// writeManifest writes the bytes of m to a file named after its digest and
// returns the path.
func (s *gpgSkopeo) writeManifest(m gpgManifest) (string, error) {
	name := filepath.Join(s.dir, "manifest-"+m.desc.Digest.Encoded())

	if err := os.WriteFile(name, m.body, 0o600); err != nil {
		return "", err
	}

	return name, nil
}

// sign runs skopeo standalone-sign on the manifest file manifest and returns
// the signature. A reason that is not empty tells why skopeo failed. The
// error reports a failure of the wrapper.
func (s *gpgSkopeo) sign(
	ctx context.Context,
	manifest, identity, key, passphraseFile string,
) (sig []byte, reason string, err error) {
	out := s.nextSignature()
	defer os.Remove(out)

	args := []string{"standalone-sign", manifest, identity, key, "-o", out}
	if passphraseFile != "" {
		args = append(args, "--passphrase-file", passphraseFile)
	}

	end, err := s.run(ctx, args, s.stdin)
	if err != nil || end.reason != "" {
		return nil, end.reason, err
	}

	sig, err = readCapped(out, maxSignatureSize)
	if err != nil {
		return nil, "", fmt.Errorf("read the signature of skopeo: %w", err)
	}

	return sig, "", nil
}

// verify runs skopeo standalone-verify on the manifest file manifest and sig.
// skopeo accepts sig when the reason of the result is empty. The error
// reports a failure of the wrapper.
func (s *gpgSkopeo) verify(
	ctx context.Context,
	manifest, identity string,
	trust gpgTrust,
	sig []byte,
) (skopeoEnd, error) {
	file := s.nextSignature()
	defer os.Remove(file)

	if err := os.WriteFile(file, sig, 0o600); err != nil {
		return skopeoEnd{}, err
	}

	args := []string{"standalone-verify"}
	if trust.keyFile != "" {
		args = append(args, "--public-key-file", trust.keyFile)
	}

	args = append(args, manifest, identity, trust.fingerprints, file)

	return s.run(ctx, args, nil)
}

func (s *gpgSkopeo) nextSignature() string {
	s.n++
	return filepath.Join(s.dir, "signature-"+strconv.Itoa(s.n))
}

// skopeoEnd is how one skopeo run ended.
type skopeoEnd struct {
	// reason is empty when skopeo exited with 0 and else tells why it
	// failed.
	reason string
	// killed reports that a signal ended skopeo, such as Ctrl-C of the
	// terminal or the OOM killer. skopeo then gave no verdict, so a failed
	// verify does not tell that a signature is bad.
	killed bool
}

// run runs skopeo with args and captures its output.
func (s *gpgSkopeo) run(ctx context.Context, args []string, stdin io.Reader) (skopeoEnd, error) {
	var output bytes.Buffer

	child := s.child
	child.args = args
	child.stdin = stdin
	child.stdout, child.stderr = &output, &output

	end, err := runChildEnd(ctx, child)
	if err != nil {
		return skopeoEnd{}, err
	}

	switch {
	case end.signal != 0:
		// An Error line that skopeo printed before the signal is not why
		// it ended.
		return skopeoEnd{reason: skopeoKilledReason(end.signal), killed: true}, nil
	case end.code != 0:
		return skopeoEnd{reason: skopeoReason(output.String(), end.code)}, nil
	default:
		return skopeoEnd{}, nil
	}
}

// skopeoKilledReason tells that the signal sig ended skopeo.
func skopeoKilledReason(sig syscall.Signal) string {
	return fmt.Sprintf("skopeo was killed by signal %d (%s)", int(sig), sig)
}

// skopeoReason returns the message of the last "Error: " line of output, or
// the exit code when there is none.
func skopeoReason(output string, code int) string {
	for _, line := range slices.Backward(strings.Split(output, "\n")) {
		if _, msg, ok := strings.Cut(line, "Error: "); ok && strings.TrimSpace(msg) != "" {
			return strings.TrimSpace(msg)
		}
	}

	return fmt.Sprintf("skopeo exited with %d", code)
}

// readCapped reads the file name, which must hold at most limit bytes.
func readCapped(name string, limit int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}

	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s holds more than %d bytes", name, limit)
	}

	return b, nil
}

// gpgTrust is the trust of gpg verify, as skopeo standalone-verify takes it.
type gpgTrust struct {
	// keyFile is the file of trusted public keys. Empty uses the keyring.
	keyFile string
	// fingerprints is a comma separated list of fingerprints, or "any" with
	// a keyFile.
	fingerprints string
}
