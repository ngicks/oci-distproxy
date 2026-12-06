package modoci

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// listRepository lists the namespace and repository directories below p and
// adds the _manifests directory when p names a repository with a ref. The
// catalog of the registry reports a repository by that directory.
func (d *driver) listRepository(ctx context.Context, p string, parsed rp.Path) ([]string, error) {
	lp := refsDir
	if parsed.Kind == rp.KindRepository {
		lp = repoDir(parsed.Name)
	}

	out, err := d.listInner(ctx, parsed, lp, func(name string) (string, error) {
		if strings.HasPrefix(name, "_") {
			return "", nil
		}

		return path.Join(p, name), nil
	})
	if err != nil || parsed.Kind != rp.KindRepository {
		return out, err
	}

	found, err := d.hasRef(ctx, parsed.Name, isRefDir)
	if err != nil {
		return nil, fmt.Errorf("modoci: list %s: %w", p, err)
	}

	if found {
		out = append(out, rp.Path{Kind: rp.KindManifests, Name: parsed.Name}.String())
	}

	return out, nil
}

func (d *driver) listManifests(ctx context.Context, p rp.Path) ([]string, error) {
	var out []string

	for _, c := range []struct {
		kind  rp.Kind
		match func(string) bool
	}{
		{rp.KindRevisions, func(name string) bool { _, ok := revisionAlg(name); return ok }},
		{rp.KindTags, isDir(tagDirName)},
	} {
		found, err := d.hasRef(ctx, p.Name, c.match)
		if err != nil {
			return nil, fmt.Errorf("modoci: list %s: %w", p, err)
		}

		if found {
			out = append(out, rp.Path{Kind: c.kind, Name: p.Name}.String())
		}
	}

	if len(out) == 0 {
		return nil, d.base.NotFound(p)
	}

	return out, nil
}

// hasRef reports whether the repository name has a ref in one of the
// directories whose name match accepts.
func (d *driver) hasRef(ctx context.Context, name string, match func(string) bool) (bool, error) {
	dirs, err := d.inner.List(ctx, repoDir(name))
	if err != nil {
		if exportdriver.IsNotFound(err) {
			return false, nil
		}

		return false, err
	}

	for _, dir := range dirs {
		if !match(path.Base(dir)) {
			continue
		}

		refs, err := d.inner.List(ctx, dir)
		if err != nil {
			if exportdriver.IsNotFound(err) {
				continue
			}

			return false, err
		}

		for _, r := range refs {
			_, err := d.inner.Stat(ctx, path.Join(r, "index.json"))
			if err == nil {
				return true, nil
			}

			if !exportdriver.IsNotFound(err) {
				return false, err
			}
		}
	}

	return false, nil
}

func isDir(want string) func(string) bool {
	return func(name string) bool { return name == want }
}

func isRefDir(name string) bool {
	_, ok := revisionAlg(name)
	return ok || name == tagDirName
}
