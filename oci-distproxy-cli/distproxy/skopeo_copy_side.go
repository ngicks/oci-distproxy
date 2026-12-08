package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/distribution/reference"
	ocidigest "github.com/opencontainers/go-digest"
)

// copyImage is an image ref of a copy.
type copyImage struct {
	// given is the ref as the report names it.
	given string
	// named is the ref with its real registry host, with :latest added to a
	// ref without tag and digest.
	named reference.Named
	// stored is the repository of named as a store holds it.
	stored string
}

func newCopyImage(r imageRef) copyImage {
	return copyImage{given: r.given, named: reference.TagNameOnly(r.named), stored: r.stored}
}

// srcSuffix returns the digest of img when it has one and else its tag, as
// ":<tag>" or "@<digest>". skopeo refuses a ref with both, and the digest
// names the source exactly.
func (img copyImage) srcSuffix() string {
	if d, ok := img.named.(reference.Digested); ok {
		return "@" + d.Digest().String()
	}

	return ":" + img.named.(reference.Tagged).Tag()
}

// destSuffix returns the tag of img when it has one and else its digest.
// The copy keeps the digest of the source, so the tag names the same
// manifest on both sides.
func (img copyImage) destSuffix() string {
	if t, ok := img.named.(reference.Tagged); ok {
		return ":" + t.Tag()
	}

	return "@" + img.named.(reference.Digested).Digest().String()
}

// walkRef returns the tag or digest that names the source manifest of img.
func (img copyImage) walkRef() string {
	return img.srcSuffix()[1:]
}

// copySide is the source or the destination of a copy.
type copySide struct {
	// name names the side in messages: source or destination.
	name string
	// flag is the prefix of the flags of the side: src or dest.
	flag   string
	remote bool
	store  StoreConfig
	// readOnly serves the store read-only.
	readOnly bool
	sess     *Session
}

// startCopySides serves the store sides of a copy. The caller closes both
// sides, also after an error.
//
// Two copies in opposite directions between two store directories would
// each hold the lock of one directory and wait for the other. Every copy
// therefore locks its two store directories in the order of their resolved
// paths, so no cycle of waits can form.
//
// A destination directory that does not exist yet is the exception. The
// source starts first: a writable directory store is created on start, and
// a source that fails would leave it behind. The lock of the new directory
// is then taken out of order and without a wait. When another process took
// it first, the source closes, and both sides start again in order.
func startCopySides(ctx context.Context, cfg Config, stderr io.Writer, src, dest *copySide) error {
	for {
		first, second, destMissing := copyStartOrder(src, dest)

		if err := first.start(ctx, cfg, stderr, false); err != nil {
			return err
		}

		err := second.start(ctx, cfg, stderr, destMissing)
		if !destMissing || !errors.Is(err, errStoreLocked) {
			return err
		}

		if err := first.close(); err != nil {
			return err
		}
	}
}

// copyStartOrder returns the side to start first and the side to start
// second. destMissing reports a destination directory that does not exist
// yet, which starts second.
func copyStartOrder(src, dest *copySide) (first, second *copySide, destMissing bool) {
	if !src.lockedDir() || !dest.lockedDir() {
		return src, dest, false
	}

	if _, err := os.Stat(dest.store.Dir); errors.Is(err, fs.ErrNotExist) {
		return src, dest, true
	}

	srcPath, srcErr := resolvePath(src.store.Dir)
	destPath, destErr := resolvePath(dest.store.Dir)

	// A path that does not resolve keeps the source first. The open of its
	// store fails on the same path anyway.
	if srcErr == nil && destErr == nil && destPath < srcPath {
		return dest, src, false
	}

	return src, dest, false
}

// lockedDir reports whether s is a store directory, whose session holds the
// lock of the directory.
func (s *copySide) lockedDir() bool {
	return !s.remote && s.store.Dir != ""
}

// start serves the store of a store side. With lockNoWait the lock of a
// store directory that another process holds fails at once with an error
// that wraps errStoreLocked.
func (s *copySide) start(ctx context.Context, cfg Config, stderr io.Writer, lockNoWait bool) error {
	if s.remote {
		return nil
	}

	sideCfg := cfg
	sideCfg.Store = s.store

	// The session serves until the child that copies exited, also after ctx
	// ended, because the child may still copy while it handles the interrupt.
	// StartSession still gets ctx, so that an interrupt ends a wait for the
	// lock of the store directory.
	sess, err := StartSession(
		ctx,
		sideCfg,
		SessionOption{
			ReadOnly:   s.readOnly,
			Stderr:     stderr,
			flags:      s.storeFlags(),
			detached:   true,
			lockNoWait: lockNoWait,
		},
	)
	if err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}

	s.sess = sess

	return nil
}

// close closes the session of s, and a later close does nothing.
func (s *copySide) close() error {
	if s.sess == nil {
		return nil
	}

	sess := s.sess
	s.sess = nil

	if err := sess.Close(); err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}

	return nil
}

// imageAddr returns the skopeo address of img on s.
func (s copySide) imageAddr(img copyImage) string {
	suffix := img.destSuffix()
	if s.name == sourceSide {
		suffix = img.srcSuffix()
	}

	if s.remote {
		return "docker://" + img.named.Name() + suffix
	}

	return "docker://" + s.sess.Addr() + "/" + img.stored + suffix
}

// digestAddr returns the skopeo address of the manifest d in the repository
// of img on s.
func (s copySide) digestAddr(img copyImage, d ocidigest.Digest) string {
	if s.remote {
		return "docker://" + img.named.Name() + "@" + d.String()
	}

	return "docker://" + s.sess.Addr() + "/" + img.stored + "@" + d.String()
}

// storeFlags returns the prefix of the store flags of s.
func (s copySide) storeFlags() storeFlags {
	return storeFlags(s.flag + "-")
}

// tlsOption returns the skopeo option that turns TLS verification off for a
// store side, which serves plain http.
func (s copySide) tlsOption() string {
	return "--" + s.flag + "-tls-verify"
}

const (
	sourceSide      = "source"
	destinationSide = "destination"
)
