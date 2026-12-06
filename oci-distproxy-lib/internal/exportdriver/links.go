package exportdriver

import (
	"sync"

	"github.com/opencontainers/go-digest"
)

// LayerLinks holds the delete marks of the layer links of the registry.
//
// An export layout stores no layer link. A blob counts as present in every
// repository once the pool holds a file of its digest, so a client that
// repeats an interrupted push finds the stored blobs, also after a restart.
// A blob delete through a repository only marks the digest deleted for that
// repository, because the pool file may belong to other repositories.
//
// A mark belongs to one digest. The pool may hold the same bytes under two
// digests, and a delete by one leaves the other present.
//
// The marks are lost on restart, and a deleted blob reappears.
type LayerLinks struct {
	mu      sync.Mutex
	deleted map[layerKey]struct{}
}

type layerKey struct {
	name string
	dgst digest.Digest
}

func NewLayerLinks() *LayerLinks {
	return &LayerLinks{deleted: map[layerKey]struct{}{}}
}

// Deleted reports whether the repository name has deleted dgst.
func (l *LayerLinks) Deleted(name string, dgst digest.Digest) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	_, ok := l.deleted[layerKey{name, dgst}]

	return ok
}

// Link clears the delete mark of dgst in name.
func (l *LayerLinks) Link(name string, dgst digest.Digest) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.deleted, layerKey{name, dgst})
}

func (l *LayerLinks) MarkDeleted(name string, dgst digest.Digest) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.deleted[layerKey{name, dgst}] = struct{}{}
}
