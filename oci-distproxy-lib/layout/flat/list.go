package flat

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// list answers List for the registry directories the layout can tell. Every
// returned path is a registry path, because the registry cuts the listed
// directory off the front of each entry.
//
// Only the upload directories list the inner driver. Everything else comes
// from the set, so a read never needs a listing of the store.
func (d *driver) list(ctx context.Context, p string, parsed rp.Path) ([]string, error) {
	switch parsed.Kind {
	case rp.KindPrefix:
		return exportdriver.PrefixChildren(p), nil
	case rp.KindUploads, rp.KindUpload:
		return d.listUploads(ctx, p, parsed)
	case rp.KindRepositories, rp.KindRepository:
		return d.listRepository(parsed)
	case rp.KindManifests, rp.KindTags, rp.KindRevisions, rp.KindRevisionAlg:
		return d.listManifests(parsed)
	case rp.KindReferrers, rp.KindReferrerSubjectAlg, rp.KindReferrerSubject,
		rp.KindReferrerAlg:
		return d.listReferrers(parsed)
	case rp.KindBlobDir, rp.KindTagDir, rp.KindTagCurrentDir, rp.KindRevisionDir,
		rp.KindLayerDir, rp.KindReferrerDir:
		if _, err := d.stat(ctx, p, parsed); err != nil {
			return nil, err
		}

		next := "link"

		switch parsed.Kind {
		case rp.KindTagDir:
			next = "current"
		case rp.KindBlobDir:
			next = "data"
		}

		return []string{path.Join(p, next)}, nil
	case rp.KindBlobs, rp.KindBlobAlg, rp.KindBlobFanout, rp.KindLayers, rp.KindLayerAlg:
		// The lists would be the whole pool, which takes a listing of the
		// store root. Only the offline garbage collector of the registry
		// lists them.
		return nil, unsupported("list", p)
	default:
		return nil, d.notFound(parsed)
	}
}

// listUploads lists an upload directory of the inner driver.
func (d *driver) listUploads(ctx context.Context, p string, parsed rp.Path) ([]string, error) {
	lp, _ := deletable(parsed)

	children, err := d.inner.List(ctx, lp)
	if err != nil {
		return nil, d.wrap("list", parsed, lp, err)
	}

	out := make([]string, 0, len(children))
	for _, c := range children {
		out = append(out, path.Join(p, path.Base(c)))
	}

	return out, nil
}

// listRepository lists the namespace and repository directories below p and
// adds the _manifests directory when p names a repository with a ref. The
// catalog of the registry reports a repository by that directory.
//
// The repositories root always exists, so the catalog of an empty store is
// empty instead of missing.
func (d *driver) listRepository(p rp.Path) ([]string, error) {
	prefix := ""
	if p.Kind == rp.KindRepository {
		prefix = p.Name + "/"
	}

	var (
		out     []string
		hasRefs bool
	)

	d.state.view(func(set *ocidir.RefSet) {
		for key := range set.Refs {
			name := splitKey(key).Name

			if name == p.Name {
				hasRefs = true
				continue
			}

			rest, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}

			first, _, _ := strings.Cut(rest, "/")
			out = append(out, rp.Path{
				Kind: rp.KindRepository,
				Name: path.Join(p.Name, first),
			}.String())
		}
	})

	slices.Sort(out)
	out = slices.Compact(out)

	if hasRefs {
		out = append(out, rp.Path{Kind: rp.KindManifests, Name: p.Name}.String())
	}

	if len(out) == 0 && p.Kind == rp.KindRepository {
		return nil, d.notFound(p)
	}

	return out, nil
}

// listManifests lists the _manifests directory of a repository and the
// directories below it down to the ref directories. Each exists only while
// it holds a ref.
func (d *driver) listManifests(p rp.Path) ([]string, error) {
	var out []string

	d.state.view(func(set *ocidir.RefSet) {
		for key := range set.Refs {
			r := splitKey(key)
			if r.Name != p.Name {
				continue
			}

			c := rp.Path{Name: p.Name}

			switch {
			case p.Kind == rp.KindManifests && r.Tag != "":
				c.Kind = rp.KindTags
			case p.Kind == rp.KindManifests:
				c.Kind = rp.KindRevisions
			case p.Kind == rp.KindTags && r.Tag != "":
				c.Kind, c.Tag = rp.KindTagDir, r.Tag
			case p.Kind == rp.KindRevisions && r.Digest != "":
				c.Kind, c.Alg = rp.KindRevisionAlg, r.Digest.Algorithm()
			case p.Kind == rp.KindRevisionAlg && r.Digest != "" &&
				r.Digest.Algorithm() == p.Alg:
				c.Kind, c.Digest = rp.KindRevisionDir, r.Digest
			default:
				continue
			}

			out = append(out, c.String())
		}
	})

	if len(out) == 0 {
		return nil, d.notFound(p)
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

// stat answers Stat for every registry path the layout can tell. A
// directory of the registry exists when the layout holds what the registry
// would keep below it.
//
// The set keeps no time of change, so the synthesized entries carry the
// zero time. The registry reads no modification time of a link or a
// directory on the request path.
func (d *driver) stat(
	ctx context.Context,
	p string,
	parsed rp.Path,
) (storagedriver.FileInfo, error) {
	switch parsed.Kind {
	case rp.KindPrefix, rp.KindBlobs, rp.KindRepositories:
		return exportdriver.DirInfo(p, time.Time{}), nil
	case rp.KindBlobData, rp.KindUpload:
		lp, _ := passthrough(parsed)
		return d.statInner(ctx, parsed, lp, false)
	case rp.KindBlobDir, rp.KindUploads:
		lp, _ := deletable(parsed)
		return d.statInner(ctx, parsed, lp, true)
	case rp.KindLayerLink, rp.KindLayerDir:
		content, fi, err := d.readLayerLink(ctx, parsed)
		if err != nil {
			return nil, err
		}

		return exportdriver.LinkInfo(
			p, parsed.Kind == rp.KindLayerDir, content, fi.ModTime(),
		), nil
	case rp.KindRevisionLink, rp.KindTagCurrentLink, rp.KindRevisionDir, rp.KindTagDir,
		rp.KindTagCurrentDir:
		content, err := d.readRefLink(parsed)
		if err != nil {
			return nil, err
		}

		asDir := parsed.Kind != rp.KindRevisionLink && parsed.Kind != rp.KindTagCurrentLink

		return exportdriver.LinkInfo(p, asDir, content, time.Time{}), nil
	case rp.KindReferrerLink, rp.KindReferrerDir:
		content, err := d.readReferrerLink(parsed)
		if err != nil {
			return nil, err
		}

		return exportdriver.LinkInfo(
			p, parsed.Kind == rp.KindReferrerDir, content, time.Time{},
		), nil
	case rp.KindRepository, rp.KindManifests, rp.KindTags, rp.KindRevisions,
		rp.KindRevisionAlg, rp.KindReferrers, rp.KindReferrerSubjectAlg,
		rp.KindReferrerSubject, rp.KindReferrerAlg:
		if _, err := d.list(ctx, p, parsed); err != nil {
			return nil, err
		}

		return exportdriver.DirInfo(p, time.Time{}), nil
	case rp.KindBlobAlg, rp.KindBlobFanout:
		return nil, unsupported("stat", p)
	default:
		return nil, d.notFound(parsed)
	}
}

// statInner stats lp and reports it under the registry path of p. asDir
// reports a file of the layout as a directory of the registry.
func (d *driver) statInner(
	ctx context.Context,
	p rp.Path,
	lp string,
	asDir bool,
) (storagedriver.FileInfo, error) {
	fi, err := d.inner.Stat(ctx, lp)
	if err != nil {
		return nil, d.wrap("stat", p, lp, err)
	}

	if asDir {
		return exportdriver.DirInfo(p.String(), fi.ModTime()), nil
	}

	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path:    p.String(),
		Size:    fi.Size(),
		ModTime: fi.ModTime(),
		IsDir:   fi.IsDir(),
	}}, nil
}
