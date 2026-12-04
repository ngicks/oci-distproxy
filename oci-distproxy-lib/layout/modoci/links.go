package modoci

import (
	"context"
	"fmt"
	"sync"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// layerLinks holds what the layout keeps of the layer links of the registry.
//
// The layout stores no layer link. A blob counts as present in every
// repository once it is in the pool, so a client that repeats an interrupted
// push finds the stored blobs, also after a restart. A blob delete through a
// repository only marks the blob deleted for that repository, because the
// pool file may belong to other repositories.
//
// An upload with a digest of another algorithm than the canonical one gets a
// link that points at the canonical digest. Such an alias stays in memory.
//
// Both maps are lost on restart: a deleted blob reappears and an alias
// digest is unknown until the blob is uploaded again.
type layerLinks struct {
	mu      sync.Mutex
	deleted map[layerKey]struct{}
	aliases map[digest.Digest]digest.Digest
}

type layerKey struct {
	name string
	dgst digest.Digest
}

func newLayerLinks() *layerLinks {
	return &layerLinks{
		deleted: map[layerKey]struct{}{},
		aliases: map[digest.Digest]digest.Digest{},
	}
}

// target returns the digest the link of dgst in name points at. ok is false
// when the repository has deleted it.
func (l *layerLinks) target(name string, dgst digest.Digest) (digest.Digest, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.deleted[layerKey{name, dgst}]; ok {
		return "", false
	}

	if target, ok := l.aliases[dgst]; ok {
		return target, true
	}

	return dgst, true
}

func (l *layerLinks) link(name string, dgst, target digest.Digest) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.deleted, layerKey{name, dgst})

	if target != dgst {
		l.aliases[dgst] = target
	}
}

func (l *layerLinks) markDeleted(name string, dgst digest.Digest) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.deleted[layerKey{name, dgst}] = struct{}{}
}

// readLayerLink returns the content of a layer link and the pool file that
// makes it present.
func (d *driver) readLayerLink(
	ctx context.Context,
	p registrypath.Path,
) ([]byte, storagedriver.FileInfo, error) {
	target, ok := d.links.target(p.Name, p.Digest)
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

	d.links.link(p.Name, p.Digest, target)

	return nil
}

func (d *driver) deleteLayerLink(ctx context.Context, p registrypath.Path) error {
	if _, _, err := d.readLayerLink(ctx, p); err != nil {
		return err
	}

	d.links.markDeleted(p.Name, p.Digest)

	return nil
}
