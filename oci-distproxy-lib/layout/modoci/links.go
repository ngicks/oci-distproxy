package modoci

import (
	"context"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// readLayerLink returns the content of a layer link and the pool file that
// makes it present.
func (d *driver) readLayerLink(
	ctx context.Context,
	p registrypath.Path,
) ([]byte, storagedriver.FileInfo, error) {
	target, ok := d.links.Target(p.Name, p.Digest)
	if !ok {
		return nil, nil, d.notFound(p)
	}

	fi, err := d.inner.Stat(ctx, blobPath(target))
	if err != nil {
		return nil, nil, d.wrap("read layer link", p, blobPath(target), err)
	}

	if fi.IsDir() {
		return nil, nil, d.notFound(p)
	}

	return []byte(target.String()), fi, nil
}

func (d *driver) writeLayerLink(p registrypath.Path, content []byte) error {
	target, err := digest.Parse(string(content))
	if err != nil {
		return fmt.Errorf("modoci: write layer link of %s@%s: %w", p.Name, p.Digest, err)
	}

	d.links.Link(p.Name, p.Digest, target)

	return nil
}

func (d *driver) deleteLayerLink(ctx context.Context, p registrypath.Path) error {
	if _, _, err := d.readLayerLink(ctx, p); err != nil {
		return err
	}

	d.links.MarkDeleted(p.Name, p.Digest)

	return nil
}
