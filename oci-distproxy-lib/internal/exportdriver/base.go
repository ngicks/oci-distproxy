package exportdriver

import (
	"context"
	"errors"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// Base holds what the drivers of the export layouts do alike: the layer
// links and the translation of the errors of the inner driver.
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
// makes it present.
func (b Base) ReadLayerLink(
	ctx context.Context,
	p rp.Path,
) ([]byte, storagedriver.FileInfo, error) {
	target, ok := b.Links.Target(p.Name, p.Digest)
	if !ok {
		return nil, nil, b.NotFound(p)
	}

	fi, err := b.Inner.Stat(ctx, b.BlobPath(target))
	if err != nil {
		return nil, nil, b.Wrap("read layer link", p, b.BlobPath(target), err)
	}

	if fi.IsDir() {
		return nil, nil, b.NotFound(p)
	}

	return []byte(target.String()), fi, nil
}

func (b Base) WriteLayerLink(p rp.Path, content []byte) error {
	target, err := digest.Parse(string(content))
	if err != nil {
		return fmt.Errorf("%s: write layer link of %s@%s: %w", b.Prefix, p.Name, p.Digest, err)
	}

	b.Links.Link(p.Name, p.Digest, target)

	return nil
}

func (b Base) DeleteLayerLink(ctx context.Context, p rp.Path) error {
	if _, _, err := b.ReadLayerLink(ctx, p); err != nil {
		return err
	}

	b.Links.MarkDeleted(p.Name, p.Digest)

	return nil
}
