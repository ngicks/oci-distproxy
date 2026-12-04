package exportdriver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/stripedlock"
)

// Base holds what the drivers of the export layouts do alike: the layer
// links, the second pool file of a blob uploaded by another digest than its
// canonical one, and the translation of the errors of the inner driver.
type Base struct {
	Inner storagedriver.StorageDriver
	Links *LayerLinks
	// DriverName is the driver name of the errors the registry type-switches
	// on.
	DriverName string
	// Prefix starts the text of every other error.
	Prefix string
	// BlobPath returns the path of a pool blob on Inner.
	BlobPath func(digest.Digest) string
	Logger   *slog.Logger
	// aliasLocks serializes the second pool files of one digest, so that
	// concurrent uploads copy and warn once.
	aliasLocks *stripedlock.Locks
}

// NewBase returns the Base of a driver named driverName that stores the pool
// blob of a digest at blobPath(digest) on inner.
func NewBase(
	inner storagedriver.StorageDriver,
	driverName, prefix string,
	blobPath func(digest.Digest) string,
	opts Options,
) Base {
	return Base{
		Inner:      inner,
		Links:      NewLayerLinks(),
		DriverName: driverName,
		Prefix:     prefix,
		BlobPath:   blobPath,
		Logger:     opts.Logger,
		aliasLocks: stripedlock.New(),
	}
}

// NotFound reports a missing registry path. The registry type-switches on
// storagedriver.PathNotFoundError without unwrapping, so it stays bare.
func (b Base) NotFound(p rp.Path) error {
	return storagedriver.PathNotFoundError{Path: p.String(), DriverName: b.DriverName}
}

// Wrap translates an error of the inner driver at layoutPath into one about
// the registry path p. The error types the registry type-switches on stay
// bare and name p.
func (b Base) Wrap(op string, p rp.Path, layoutPath string, err error) error {
	if IsNotFound(err) {
		return b.NotFound(p)
	}

	if e, ok := errors.AsType[storagedriver.InvalidOffsetError](err); ok {
		return storagedriver.InvalidOffsetError{
			Path:       p.String(),
			Offset:     e.Offset,
			DriverName: b.DriverName,
		}
	}

	return fmt.Errorf("%s: %s %s at %s: %w", b.Prefix, op, p, layoutPath, err)
}

// StatInner stats lp and reports it under the registry path of p. asDir
// reports a file of the layout as a directory of the registry.
func (b Base) StatInner(
	ctx context.Context,
	p rp.Path,
	lp string,
	asDir bool,
) (storagedriver.FileInfo, error) {
	fi, err := b.Inner.Stat(ctx, lp)
	if err != nil {
		return nil, b.Wrap("stat", p, lp, err)
	}

	if asDir {
		return DirInfo(p.String(), fi.ModTime()), nil
	}

	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path:    p.String(),
		Size:    fi.Size(),
		ModTime: fi.ModTime(),
		IsDir:   fi.IsDir(),
	}}, nil
}

// ReadLayerLink returns the content of a layer link and the pool file that
// makes it present. The content is the digest of the link itself, because
// the pool holds every linked blob under the digest of its link.
func (b Base) ReadLayerLink(
	ctx context.Context,
	p rp.Path,
) ([]byte, storagedriver.FileInfo, error) {
	if b.Links.Deleted(p.Name, p.Digest) {
		return nil, nil, b.NotFound(p)
	}

	lp := b.BlobPath(p.Digest)

	fi, err := b.Inner.Stat(ctx, lp)
	if err != nil {
		return nil, nil, b.Wrap("read layer link", p, lp, err)
	}

	if fi.IsDir() {
		return nil, nil, b.NotFound(p)
	}

	return []byte(p.Digest.String()), fi, nil
}

// WriteLayerLink clears the delete mark of the link. A link whose content
// names another digest than its own is the alias link of an upload by a
// non-canonical digest, and the pool gets a second file of the blob under
// the digest of the link.
func (b Base) WriteLayerLink(ctx context.Context, p rp.Path, content []byte) error {
	target, err := digest.Parse(string(content))
	if err != nil {
		return fmt.Errorf("%s: write layer link of %s@%s: %w", b.Prefix, p.Name, p.Digest, err)
	}

	if target != p.Digest {
		if err := b.storeAlias(ctx, p, target); err != nil {
			return err
		}
	}

	b.Links.Link(p.Name, p.Digest)

	return nil
}

func (b Base) DeleteLayerLink(ctx context.Context, p rp.Path) error {
	if _, _, err := b.ReadLayerLink(ctx, p); err != nil {
		return err
	}

	b.Links.MarkDeleted(p.Name, p.Digest)

	return nil
}
