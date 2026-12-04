package prune

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"path"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// Paths of the modified-oci layout. The modoci package keeps its own copy
// unexported, and prune reads the files the layout documents.
const (
	modociBlobsDir  = "/blobs"
	modociRefsDir   = "/refs"
	modociTagDir    = "_tag"
	modociReferrers = "_referrers"
)

func (s *scan) modoci(ctx context.Context) error {
	if _, err := list(ctx, s.inner, "/"); err != nil {
		return err
	}

	err := refuseMarkers(ctx, s.inner, exportlayout.ModifiedOci, registryRoot, flatRefSet)
	if err != nil {
		return err
	}

	hasBlobs, err := exists(ctx, s.inner, modociBlobsDir)
	if err != nil {
		return err
	}

	hasRefs, err := exists(ctx, s.inner, modociRefsDir)
	if err != nil {
		return err
	}

	if hasBlobs && !hasRefs {
		return fmt.Errorf(
			"prune: store has %s but no %s, so every blob would look floating; "+
				"is it a store of layout %s?",
			modociBlobsDir, modociRefsDir, exportlayout.ModifiedOci,
		)
	}

	s.reach = newReach(s.inner, modociBlobPath)

	if err := s.modociPool(ctx); err != nil {
		return err
	}

	if err := s.modociRefs(ctx, modociRefsDir); err != nil {
		return err
	}

	return s.scanUploads(ctx)
}

func modociBlobPath(dgst digest.Digest) string {
	return path.Join(modociBlobsDir, dgst.Algorithm().String(), dgst.Encoded())
}

// modociPool lists blobs/<alg>/<hex>. Other names are left alone.
func (s *scan) modociPool(ctx context.Context) error {
	algs, err := list(ctx, s.inner, modociBlobsDir)
	if err != nil {
		return err
	}

	for _, a := range algs {
		if !a.isDir {
			continue
		}

		files, err := list(ctx, s.inner, a.path)
		if err != nil {
			return err
		}

		isBlob := func(name string) bool {
			_, ok := parseBlob(a.name, name)
			return ok
		}

		for _, f := range files {
			if s.addTemporary(f, isBlob) || f.isDir {
				continue
			}

			if dgst, ok := parseBlob(a.name, f.name); ok {
				s.pool = append(s.pool, poolBlob{Item{Path: f.path, Size: f.size}, dgst})
			}
		}
	}

	return nil
}

// modociRefs walks a namespace or repository directory of refs/. A name
// component never starts with an underscore, so an underscore entry is a
// directory of the layout. An unknown one may hold refs of a newer version,
// and ignoring it could prune their blobs.
func (s *scan) modociRefs(ctx context.Context, dir string) error {
	entries, err := list(ctx, s.inner, dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if !e.isDir {
			continue
		}

		switch name, ok := strings.CutPrefix(e.name, "_"); {
		case !ok:
			err = s.modociRefs(ctx, e.path)
		case e.name == modociTagDir:
			err = s.modociRefDirs(ctx, e.path, "")
		case e.name == modociReferrers:
			err = s.modociReferrers(ctx, e.path)
		case digest.Algorithm(name).Available():
			err = s.modociRefDirs(ctx, e.path, digest.Algorithm(name))
		default:
			err = fmt.Errorf("prune: unknown directory %s in the refs of the store", e.path)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// modociRefDirs reads the ref directories in _tag, or in _<alg> when alg
// is set. A directory of _<alg> whose name is no digest is no ref, and the
// layout driver never reads it.
func (s *scan) modociRefDirs(ctx context.Context, dir string, alg digest.Algorithm) error {
	entries, err := list(ctx, s.inner, dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if !e.isDir {
			continue
		}

		var dgst digest.Digest

		if alg != "" {
			var ok bool
			if dgst, ok = parseBlob(alg.String(), e.name); !ok {
				continue
			}
		}

		if err := s.modociRef(ctx, e.path, dgst); err != nil {
			return err
		}
	}

	return nil
}

// modociRef reads one ref directory. index.json commits a ref, so a
// directory with oci-layout alone is a write that never finished.
func (s *scan) modociRef(ctx context.Context, dir string, dgst digest.Digest) error {
	entries, err := list(ctx, s.inner, dir)
	if err != nil {
		return err
	}

	var layout, index *entry

	for _, e := range entries {
		s.addTemporary(e, func(target string) bool {
			return target == ocispec.ImageLayoutFile || target == ocispec.ImageIndexFile
		})

		switch {
		case e.isDir:
		case e.name == ocispec.ImageLayoutFile:
			layout = &e
		case e.name == ocispec.ImageIndexFile:
			index = &e
		}
	}

	switch {
	case index != nil && layout == nil:
		return fmt.Errorf("prune: ref %s has %s but no %s",
			dir, ocispec.ImageIndexFile, ocispec.ImageLayoutFile)
	case index == nil && layout != nil:
		s.temporary = append(s.temporary, Item{Path: layout.path, Size: layout.size})
		return nil
	case index == nil:
		return nil
	}

	desc, err := s.readModociRef(ctx, layout.path, index.path)
	if err != nil {
		return fmt.Errorf("prune: ref %s: %w", dir, err)
	}

	if err := s.reach.root(ctx, desc.Digest, "ref "+dir); err != nil {
		return err
	}

	// The layout driver refuses a digest ref whose descriptor names another
	// digest, but the blob of its name may still be wanted by whoever made
	// the mismatch.
	if dgst != "" && dgst != desc.Digest {
		return s.reach.root(ctx, dgst, "ref "+dir)
	}

	return nil
}

func (s *scan) readModociRef(
	ctx context.Context,
	layoutPath, indexPath string,
) (ocispec.Descriptor, error) {
	layout, err := s.inner.GetContent(ctx, layoutPath)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("read %s: %w", layoutPath, err)
	}

	index, err := s.inner.GetContent(ctx, indexPath)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("read %s: %w", indexPath, err)
	}

	// ocidir.Decode takes the two files folded into one object, the form
	// refset.json stores. Marshal checks that each file is valid JSON.
	folded, err := json.Marshal(map[string]jsontext.Value{
		ocispec.ImageLayoutFile: layout,
		ocispec.ImageIndexFile:  index,
	})
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("decode %s and %s: %w", layoutPath, indexPath, err)
	}

	dir, err := ocidir.Decode(folded)
	if err != nil {
		return ocispec.Descriptor{}, err
	}

	return dir.Descriptor()
}

// modociReferrers reads _referrers/<subject>/<referrer>. Each marker is a
// root of its own, so a marker never points at a pruned blob even when the
// referrer has no digest ref.
func (s *scan) modociReferrers(ctx context.Context, dir string) error {
	subjects, err := list(ctx, s.inner, dir)
	if err != nil {
		return err
	}

	for _, subject := range subjects {
		if !subject.isDir {
			continue
		}

		markers, err := list(ctx, s.inner, subject.path)
		if err != nil {
			return err
		}

		for _, m := range markers {
			if m.isDir ||
				s.addTemporary(m, func(t string) bool { _, ok := decodeMarker(t); return ok }) {
				continue
			}

			// The layout driver skips a name that is no digest, so such a file
			// names no blob.
			if dgst, ok := decodeMarker(m.name); ok {
				if err := s.reach.root(ctx, dgst, "referrer "+m.path); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// decodeMarker decodes the name of a referrer marker: the hex of a sha256
// digest, or <alg>_<hex> for any other algorithm.
func decodeMarker(name string) (digest.Digest, bool) {
	if alg, hex, ok := strings.Cut(name, "_"); ok {
		return parseBlob(alg, hex)
	}

	return parseBlob(digest.SHA256.String(), name)
}
