package writeonce

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// driver holds a stripe of locks only for one check followed by one write,
// open or rename.
type driver struct {
	inner storagedriver.StorageDriver
	locks *stripedLocks
}

func (d *driver) Name() string {
	return d.inner.Name()
}

func (d *driver) GetContent(ctx context.Context, p string) ([]byte, error) {
	return d.inner.GetContent(ctx, p)
}

func (d *driver) PutContent(ctx context.Context, p string, content []byte) error {
	if registrypath.IsUpload(p) {
		return d.inner.PutContent(ctx, p, content)
	}

	unlock := d.locks.Lock(p)
	defer unlock()

	existing, err := d.inner.GetContent(ctx, p)

	switch {
	case err == nil:
		if bytes.Equal(existing, content) || isSelfLayerLink(p, existing) {
			return nil
		}

		return fmt.Errorf("writeonce: put content %q: %w", p, ErrExists)
	case isNotFound(err):
		return d.inner.PutContent(ctx, p, content)
	default:
		return err
	}
}

func (d *driver) Reader(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	return d.inner.Reader(ctx, p, offset)
}

func (d *driver) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	if registrypath.IsUpload(p) {
		return d.inner.Writer(ctx, p, appendMode)
	}

	unlock := d.locks.Lock(p)
	defer unlock()

	_, err := d.inner.Stat(ctx, p)

	switch {
	case err == nil:
		return nil, fmt.Errorf("writeonce: open writer %q: %w", p, ErrExists)
	case isNotFound(err):
		return d.inner.Writer(ctx, p, appendMode)
	default:
		return nil, err
	}
}

func (d *driver) Stat(ctx context.Context, p string) (storagedriver.FileInfo, error) {
	return d.inner.Stat(ctx, p)
}

func (d *driver) List(ctx context.Context, p string) ([]string, error) {
	return d.inner.List(ctx, p)
}

func (d *driver) Move(ctx context.Context, sourcePath, destPath string) error {
	if registrypath.IsUpload(destPath) {
		return d.inner.Move(ctx, sourcePath, destPath)
	}

	unlock := d.locks.Lock(destPath)
	defer unlock()

	_, err := d.inner.Stat(ctx, destPath)

	switch {
	case err == nil:
		if registrypath.IsBlobData(destPath) {
			return nil
		}

		return fmt.Errorf("writeonce: move %q to %q: %w", sourcePath, destPath, ErrExists)
	case isNotFound(err):
		return d.inner.Move(ctx, sourcePath, destPath)
	default:
		return err
	}
}

func (d *driver) Delete(ctx context.Context, p string) error {
	return d.inner.Delete(ctx, p)
}

func (d *driver) RedirectURL(r *http.Request, p string) (string, error) {
	return d.inner.RedirectURL(r, p)
}

func (d *driver) Walk(
	ctx context.Context,
	p string,
	f storagedriver.WalkFn,
	options ...func(*storagedriver.WalkOptions),
) error {
	return d.inner.Walk(ctx, p, f, options...)
}

// isSelfLayerLink reports whether p is the layer link of a non-canonical
// digest whose content existing names that digest itself. An export layout
// stores a blob uploaded by a non-canonical digest under that digest too and
// reads its link so. The registry writes the canonical digest into the link
// on a repeated upload, and both name blobs that the registry verified
// against the digest of the link, so the existing link already says what the
// write would. A canonical link always names its own digest, so it stays
// under the plain comparison.
func isSelfLayerLink(p string, existing []byte) bool {
	parsed := registrypath.Parse(p)

	return parsed.Kind == registrypath.KindLayerLink &&
		parsed.Digest.Algorithm() != digest.Canonical &&
		string(existing) == parsed.Digest.String()
}

func isNotFound(err error) bool {
	_, ok := errors.AsType[storagedriver.PathNotFoundError](err)
	return ok
}
