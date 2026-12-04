package exportdriver

import (
	"sync"

	"github.com/opencontainers/go-digest"
)

// LayerLinks holds what an export layout keeps of the layer links of the
// registry.
//
// An export layout stores no layer link. A blob counts as present in every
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
type LayerLinks struct {
	mu      sync.Mutex
	deleted map[layerKey]struct{}
	aliases map[digest.Digest]digest.Digest
}

type layerKey struct {
	name string
	dgst digest.Digest
}

func NewLayerLinks() *LayerLinks {
	return &LayerLinks{
		deleted: map[layerKey]struct{}{},
		aliases: map[digest.Digest]digest.Digest{},
	}
}

// Target returns the digest the link of dgst in name points at. ok is false
// when the repository has deleted it.
func (l *LayerLinks) Target(name string, dgst digest.Digest) (digest.Digest, bool) {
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

// Link clears the delete mark of dgst in name and records target as its
// alias when the two differ.
func (l *LayerLinks) Link(name string, dgst, target digest.Digest) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.deleted, layerKey{name, dgst})

	if target != dgst {
		l.aliases[dgst] = target
	}
}

func (l *LayerLinks) MarkDeleted(name string, dgst digest.Digest) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.deleted[layerKey{name, dgst}] = struct{}{}
}
