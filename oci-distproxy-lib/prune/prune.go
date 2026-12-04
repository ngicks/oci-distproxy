// Package prune finds and removes what an interrupted push leaves in an
// export store: pool blobs that no ref reaches, upload leftovers and the
// temporary files of interrupted atomic writes.
//
// Prune reads the files of the store directly through the inner driver of
// the store. No server may run on the store while a plan is made or applied.
// A running server keeps its push bookkeeping in memory, so a blob it has
// just received looks floating to prune, and its layout driver does not
// expect files to vanish below it.
//
// A plan keeps whatever prune cannot interpret. NewPlan fails instead of
// guessing when a ref, a referrer or a manifest reachable from them cannot
// be decoded, when the store holds entries of an unknown kind where refs
// live, when the directory holds the files of another layout, or when a
// ref, a referrer or a manifest names a blob by a digest of another
// algorithm than sha256 that the pool lacks.
//
// A store with blobs and no refs at all is what an interrupted first push
// leaves. Its plan lists every pool blob as floating.
package prune

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// Item is one file a plan removes.
type Item struct {
	Path string // path inside the store, as the inner driver names it
	Size int64
}

// Plan lists the files Apply removes. Every slice is sorted by path.
type Plan struct {
	Blobs     []Item // pool blobs no ref reaches
	Uploads   []Item // files of uploads under .uploads
	Temporary []Item // leftovers of interrupted atomic writes
}

// NewPlan scans the store on inner, which holds layout, and lists what
// Apply would remove. inner is the driver of the store directory itself,
// not the export driver on top of it.
//
// A blob is reachable from every ref and every recorded referrer: the
// manifest the ref names, the children of an index and the config and
// layers of a manifest. The subject of a manifest is not reachable through
// it, because a referrer does not own its subject. A blob that a manifest
// names but the pool lacks is skipped, because a store may hold a subset of
// the platforms of an index. A missing blob named by a digest of another
// algorithm than sha256 fails the plan instead, because the pool may hold it
// under its sha256 digest.
func NewPlan(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	layout exportlayout.Layout,
) (Plan, error) {
	s := &scan{inner: inner}

	var err error

	switch layout {
	case exportlayout.ModifiedOci:
		err = s.modoci(ctx)
	case exportlayout.Flat:
		err = s.flat(ctx)
	case exportlayout.Registry:
		// The registry layout has a garbage collector of its own that reads
		// the links of its repositories, which this scan does not know.
		return Plan{}, fmt.Errorf(
			"prune: layout %q is not supported, prune takes %q or %q",
			layout, exportlayout.ModifiedOci, exportlayout.Flat,
		)
	default:
		return Plan{}, fmt.Errorf(
			"prune: unknown layout %q, want %q or %q",
			layout, exportlayout.ModifiedOci, exportlayout.Flat,
		)
	}

	if err != nil {
		return Plan{}, err
	}

	if err := s.refuseAliases(); err != nil {
		return Plan{}, err
	}

	return s.plan(), nil
}

// scan collects the plan of one store.
type scan struct {
	inner storagedriver.StorageDriver
	reach *reach

	// pool holds every pool file whose name is a digest.
	pool      []poolBlob
	uploads   []Item
	temporary []Item
}

func (s *scan) plan() Plan {
	var p Plan

	for _, b := range s.pool {
		if !s.reach.marked(b.digest) {
			p.Blobs = append(p.Blobs, b.item)
		}
	}

	p.Uploads = s.uploads
	p.Temporary = s.temporary

	for _, items := range []*[]Item{&p.Blobs, &p.Uploads, &p.Temporary} {
		slices.SortFunc(*items, func(a, b Item) int { return cmp.Compare(a.Path, b.Path) })
	}

	return p
}

// refuseAliases fails when a reachable digest of another algorithm than
// the canonical one is missing from the pool. The registry stores an upload
// under its canonical digest and keeps the other digest as an alias in
// memory only. The pool file of such a digest is reachable, but no file name
// tells which one it is.
func (s *scan) refuseAliases() error {
	pool := make(map[digest.Digest]struct{}, len(s.pool))
	for _, b := range s.pool {
		pool[b.digest] = struct{}{}
	}

	for _, dgst := range slices.Sorted(maps.Keys(s.reach.reachable)) {
		if dgst.Algorithm() == digest.Canonical {
			continue
		}

		if _, ok := pool[dgst]; !ok {
			return fmt.Errorf(
				"prune: the store names %s, which the pool lacks: the pool may hold it "+
					"under its %s digest, which prune cannot tell",
				dgst, digest.Canonical,
			)
		}
	}

	return nil
}

// errNeedsDirectory wraps the error of a store that cannot list, such as a
// store on a plain HTTP file server.
var errNeedsDirectory = errors.New("prune needs a store on a directory that it can list")
