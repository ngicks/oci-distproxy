package prune

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// flatRefSet is the file that holds every ref of a flat store.
const flatRefSet = "/refset.json"

func (s *scan) flat(ctx context.Context) error {
	entries, err := list(ctx, s.inner, "/")
	if err != nil {
		return err
	}

	err = refuseMarkers(
		ctx,
		s.inner,
		exportlayout.Flat,
		registryRoot,
		modociRefsDir,
		modociBlobsDir,
	)
	if err != nil {
		return err
	}

	s.reach = newReach(s.inner, flatBlobPath)

	hasRefSet := false

	for _, e := range entries {
		if e.path == flatRefSet {
			// The layout driver fails to read such a store. Skipping the
			// entry would take every blob as floating.
			if e.isDir {
				return fmt.Errorf("prune: %s is a directory", flatRefSet)
			}

			hasRefSet = true

			continue
		}

		if s.addTemporary(e, isFlatTarget) || e.isDir {
			continue
		}

		if dgst, ok := parseFlatBlob(e.name); ok {
			s.pool = append(s.pool, poolBlob{Item{Path: e.path, Size: e.size}, dgst})
		}
	}

	// A store without refset.json is what an interrupted first push leaves,
	// so every blob in its pool is floating.
	if hasRefSet {
		if err := s.flatRoots(ctx); err != nil {
			return err
		}
	}

	return s.scanUploads(ctx)
}

func flatBlobPath(dgst digest.Digest) string {
	return "/" + dgst.Algorithm().String() + "_" + dgst.Encoded()
}

// isFlatTarget reports whether the store root of the flat layout holds a
// file of name that the layout writes atomically.
func isFlatTarget(name string) bool {
	if "/"+name == flatRefSet {
		return true
	}

	_, ok := parseFlatBlob(name)

	return ok
}

// flatRoots marks every ref and every referrer of refset.json.
func (s *scan) flatRoots(ctx context.Context) error {
	b, err := s.inner.GetContent(ctx, flatRefSet)
	if err != nil {
		return fmt.Errorf("prune: read %s: %w", flatRefSet, err)
	}

	var set ocidir.RefSet
	if err := json.Unmarshal(b, &set); err != nil {
		return fmt.Errorf("prune: %w", err)
	}

	// A key this version does not know may hold refs of a newer one. The
	// server only warns about it, but prune would delete their blobs.
	if len(set.Unknown) > 0 {
		return fmt.Errorf("prune: %s has keys prune does not know: %s",
			flatRefSet, strings.Join(slices.Sorted(maps.Keys(set.Unknown)), ", "))
	}

	for _, key := range slices.Sorted(maps.Keys(set.Refs)) {
		desc, err := set.Refs[key].Dir.Descriptor()
		if err != nil {
			return fmt.Errorf("prune: %s: ref %s: %w", flatRefSet, key, err)
		}

		if err := s.reach.root(ctx, desc.Digest, "ref "+key); err != nil {
			return err
		}
	}

	for _, name := range slices.Sorted(maps.Keys(set.Referrers)) {
		subjects := set.Referrers[name]

		for _, subject := range slices.Sorted(maps.Keys(subjects)) {
			for _, referrer := range subjects[subject] {
				from := fmt.Sprintf("referrer %s of %s@%s", referrer, name, subject)
				if err := s.reach.root(ctx, referrer, from); err != nil {
					return err
				}
			}
		}
	}

	return nil
}
