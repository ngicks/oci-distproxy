package modoci

import (
	"context"
	"path"
	"slices"

	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// list answers List for the registry directories the layout can tell. Every
// returned path is a registry path, because the registry cuts the listed
// directory off the front of each entry.
func (d *driver) list(ctx context.Context, p string, parsed rp.Path) ([]string, error) {
	child := func(k rp.Kind, set func(*rp.Path)) string {
		c := rp.Path{Kind: k, Name: parsed.Name, Subject: parsed.Subject}
		set(&c)

		return c.String()
	}

	switch parsed.Kind {
	case rp.KindPrefix:
		return prefixChildren(p), nil
	case rp.KindUploads, rp.KindUpload:
		lp, _ := deletable(parsed)

		return d.listInner(ctx, parsed, lp, func(name string) (string, error) {
			return path.Join(p, name), nil
		})
	case rp.KindBlobs:
		return d.listInner(ctx, parsed, blobsDir, func(name string) (string, error) {
			if alg := digest.Algorithm(name); alg.Available() {
				return child(rp.KindBlobAlg, func(c *rp.Path) { c.Alg = alg }), nil
			}

			return "", nil
		})
	case rp.KindBlobAlg, rp.KindBlobFanout:
		return d.listBlobs(ctx, parsed)
	case rp.KindBlobDir:
		if _, err := d.stat(ctx, p, parsed); err != nil {
			return nil, err
		}

		return []string{path.Join(p, "data")}, nil
	case rp.KindRepositories, rp.KindRepository:
		return d.listRepository(ctx, p, parsed)
	case rp.KindManifests:
		return d.listManifests(ctx, parsed)
	case rp.KindTags:
		return d.listRefs(ctx, parsed, tagDirName, func(name string) string {
			return child(rp.KindTagDir, func(c *rp.Path) { c.Tag = name })
		})
	case rp.KindRevisions:
		return d.listInner(ctx, parsed, repoDir(parsed.Name), func(name string) (string, error) {
			alg, ok := revisionAlg(name)
			if !ok {
				return "", nil
			}

			found, err := d.hasRef(ctx, parsed.Name, isDir(name))
			if err != nil || !found {
				return "", err
			}

			return child(rp.KindRevisionAlg, func(c *rp.Path) { c.Alg = alg }), nil
		})
	case rp.KindRevisionAlg:
		return d.listRefs(ctx, parsed, "_"+parsed.Alg.String(), func(name string) string {
			dgst := digest.NewDigestFromEncoded(parsed.Alg, name)
			if dgst.Validate() != nil {
				return ""
			}

			return child(rp.KindRevisionDir, func(c *rp.Path) { c.Digest = dgst })
		})
	case rp.KindTagDir, rp.KindTagCurrentDir, rp.KindRevisionDir, rp.KindLayerDir,
		rp.KindReferrerDir:
		if _, err := d.stat(ctx, p, parsed); err != nil {
			return nil, err
		}

		next := "link"
		if parsed.Kind == rp.KindTagDir {
			next = "current"
		}

		return []string{path.Join(p, next)}, nil
	case rp.KindReferrers, rp.KindReferrerSubjectAlg, rp.KindReferrerSubject,
		rp.KindReferrerAlg:
		return d.listReferrers(ctx, parsed)
	case rp.KindLayers, rp.KindLayerAlg:
		// Every pool blob is a layer of every repository, so the list would
		// be the pool. Only the offline garbage collector of the registry
		// lists it.
		return nil, unsupported("list", p)
	default:
		return nil, d.notFound(parsed)
	}
}

// listInner lists the layout directory lp and maps each entry name to a
// registry path. An entry that maps to "" is left out.
func (d *driver) listInner(
	ctx context.Context,
	p rp.Path,
	lp string,
	mapName func(name string) (string, error),
) ([]string, error) {
	children, err := d.inner.List(ctx, lp)
	if err != nil {
		return nil, d.wrap("list", p, lp, err)
	}

	out := make([]string, 0, len(children))

	for _, c := range children {
		mapped, err := mapName(path.Base(c))
		if err != nil {
			return nil, err
		}

		if mapped != "" {
			out = append(out, mapped)
		}
	}

	return out, nil
}

// listRefs lists the refs under the directory dirName of the repository of
// p, keeping only the refs that have their index.json.
func (d *driver) listRefs(
	ctx context.Context,
	p rp.Path,
	dirName string,
	mapName func(name string) string,
) ([]string, error) {
	lp := path.Join(repoDir(p.Name), dirName)

	return d.listInner(ctx, p, lp, func(name string) (string, error) {
		r := ref{name: p.Name, tag: name}
		if dirName != tagDirName {
			r = ref{name: p.Name, dgst: digest.NewDigestFromEncoded(p.Alg, name)}
		}

		ok, err := d.refExists(ctx, r)
		if err != nil || !ok {
			return "", err
		}

		return mapName(name), nil
	})
}

func (d *driver) listBlobs(ctx context.Context, p rp.Path) ([]string, error) {
	var out []string

	lp := path.Join(blobsDir, p.Alg.String())

	_, err := d.listInner(ctx, p, lp, func(name string) (string, error) {
		dgst := digest.NewDigestFromEncoded(p.Alg, name)
		if dgst.Validate() != nil {
			return "", nil
		}

		c := rp.Path{Kind: rp.KindBlobFanout, Alg: p.Alg, Fanout: name[:2]}
		if p.Kind == rp.KindBlobFanout {
			if c.Fanout != p.Fanout {
				return "", nil
			}

			c = rp.Path{Kind: rp.KindBlobDir, Digest: dgst}
		}

		out = append(out, c.String())

		return "", nil
	})
	if err != nil {
		return nil, err
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

func prefixChildren(p string) []string {
	switch p {
	case "/":
		return []string{"/docker"}
	case "/docker":
		return []string{"/docker/registry"}
	case "/docker/registry":
		return []string{rp.Root}
	default:
		return []string{rp.BlobsRoot, rp.RepositoriesRoot}
	}
}
