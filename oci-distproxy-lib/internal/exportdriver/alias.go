package exportdriver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// storeAlias makes the pool hold the blob of canonical under the digest of
// the layer link p as well.
//
// The registry stores an upload by a non-canonical digest once, under its
// canonical digest, and links the other digest to it. An export layout
// keeps no link, so a file of the pool named by the other digest is the
// only record of it that survives a restart and an export of the store.
//
// The bytes are not hashed again. The registry verified them against the
// digest of the link before it moved the upload into the pool.
func (b Base) storeAlias(ctx context.Context, p rp.Path, canonical digest.Digest) error {
	alias := p.Digest

	unlock := b.aliasLocks.Lock(alias.String())
	defer unlock()

	src := b.BlobPath(canonical)

	fi, err := b.Inner.Stat(ctx, src)
	if err != nil {
		return fmt.Errorf("%s: link %s@%s to %s: stat %s: %w",
			b.Prefix, p.Name, alias, canonical, src, err)
	}

	dst := b.BlobPath(alias)

	switch _, err := b.Inner.Stat(ctx, dst); {
	case err == nil:
		return nil
	case !IsNotFound(err):
		return fmt.Errorf("%s: link %s@%s to %s: stat %s: %w",
			b.Prefix, p.Name, alias, canonical, dst, err)
	}

	if err := b.copyFile(ctx, src, dst); err != nil {
		return fmt.Errorf("%s: link %s@%s to %s: copy %s to %s: %w",
			b.Prefix, p.Name, alias, canonical, src, dst, err)
	}

	b.Logger.WarnContext(ctx,
		"export layout: blob uploaded by a non-canonical digest is stored twice, "+
			"under both digests",
		slog.String("repository", p.Name),
		slog.String("digest", alias.String()),
		slog.String("canonical", canonical.String()),
		slog.Int64("size", fi.Size()),
	)

	return nil
}

// copyFile streams src into a temporary sibling of dst and moves it into
// place, so that dst never holds a part of the blob. The temporary name is
// the one the atomic PutContent of vrootdriver uses, which prune knows.
// PutContent itself would hold the whole blob in memory.
func (b Base) copyFile(ctx context.Context, src, dst string) error {
	r, err := b.Inner.Reader(ctx, src, 0)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()

	temp := dst + "." + rand.Text() + ".tmp"

	w, err := b.Inner.Writer(ctx, temp, false)
	if err != nil {
		return err
	}

	_, err = io.Copy(w, r)
	if err == nil {
		err = w.Commit(ctx)
	}

	if err != nil {
		return errors.Join(err, w.Cancel(ctx))
	}

	if err := w.Close(); err != nil {
		return errors.Join(err, b.removeTemp(ctx, temp))
	}

	if err := b.Inner.Move(ctx, temp, dst); err != nil {
		return errors.Join(err, b.removeTemp(ctx, temp))
	}

	return nil
}

func (b Base) removeTemp(ctx context.Context, temp string) error {
	if err := b.Inner.Delete(ctx, temp); err != nil && !IsNotFound(err) {
		return err
	}

	return nil
}
