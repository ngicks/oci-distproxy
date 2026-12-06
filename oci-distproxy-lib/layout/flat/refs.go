package flat

import (
	"context"
	"fmt"
	"strings"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// refOf returns the ref a revision or tag path of the registry addresses.
func refOf(p rp.Path) ocidir.Ref {
	switch p.Kind {
	case rp.KindRevisionDir, rp.KindRevisionLink:
		return ocidir.Ref{Name: p.Name, Digest: p.Digest}
	default:
		return ocidir.Ref{Name: p.Name, Tag: p.Tag}
	}
}

// readRefLink returns the digest text the registry keeps in the link file of
// the ref of p.
func (d *driver) readRefLink(p rp.Path) ([]byte, error) {
	r := refOf(p)

	var (
		entry ocidir.RefSetEntry
		found bool
	)

	d.state.view(func(set *ocidir.RefSet) { entry, found = set.Refs[r.String()] })

	if !found {
		return nil, d.base.NotFound(p)
	}

	// The decode of refset.json and the writes of this driver check the
	// descriptor, so this fails only on a broken invariant. It must not look
	// like a missing ref to callers that unwrap, such as the write-once
	// driver.
	desc, err := entry.Dir.Descriptor()
	if err != nil {
		return nil, fmt.Errorf("flat: read ref %s in %s: %w", r, refSetPath, err)
	}

	return []byte(desc.Digest.String()), nil
}

// writeRefLink sets the ref of p to the manifest digest the registry links.
func (d *driver) writeRefLink(ctx context.Context, p rp.Path, content []byte) error {
	r := refOf(p)

	dgst, err := digest.Parse(string(content))
	if err != nil {
		return fmt.Errorf("flat: write ref %s: link content: %w", r, err)
	}

	if r.Digest != "" && dgst != r.Digest {
		return fmt.Errorf("flat: write ref %s: link content names %s", r, dgst)
	}

	body, err := d.inner.GetContent(ctx, blobPath(dgst))
	if err != nil {
		return fmt.Errorf("flat: write ref %s: read manifest %s: %w", r, blobPath(dgst), err)
	}

	dir, err := exportdriver.NewRefDir(body, dgst, r.Tag)
	if err != nil {
		return fmt.Errorf("flat: write ref %s: %w", r, err)
	}

	err = d.state.update(ctx, d.inner, func(next *ocidir.RefSet) error {
		next.Refs[r.String()] = ocidir.RefSetEntry{Dir: dir}
		return nil
	})
	if err != nil {
		return fmt.Errorf("flat: write ref %s: %w", r, err)
	}

	return nil
}

func (d *driver) deleteRef(ctx context.Context, p rp.Path) error {
	r := refOf(p)

	err := d.state.update(ctx, d.inner, func(next *ocidir.RefSet) error {
		if _, ok := next.Refs[r.String()]; !ok {
			return errMissing
		}

		delete(next.Refs, r.String())

		return nil
	})

	return d.updateError(p, "delete ref "+r.String(), err)
}

// deleteRepository removes the refs, the referrers and the uploads of a
// repository, and of the repositories nested below its name, as the
// registry layout does.
func (d *driver) deleteRepository(ctx context.Context, p rp.Path) error {
	found := false

	err := d.state.update(ctx, d.inner, func(next *ocidir.RefSet) error {
		for key := range next.Refs {
			if inRepository(splitKey(key).Name, p.Name) {
				delete(next.Refs, key)

				found = true
			}
		}

		for name := range next.Referrers {
			if inRepository(name, p.Name) {
				delete(next.Referrers, name)

				found = true
			}
		}

		return nil
	})
	if err != nil {
		return d.updateError(p, "delete repository "+p.Name, err)
	}

	lp := exportdriver.RepositoryUploads(p.Name)

	err = d.inner.Delete(ctx, lp)
	if err != nil && !exportdriver.IsNotFound(err) {
		return d.base.Wrap("delete", p, lp, err)
	}

	if !found && err != nil {
		return d.base.NotFound(p)
	}

	return nil
}

// splitKey returns the ref of a key of the set. Every key of the set has
// been parsed once, so the split needs no checks.
func splitKey(key string) ocidir.Ref {
	if name, dgst, ok := strings.CutLast(key, "@"); ok {
		return ocidir.Ref{Name: name, Digest: digest.Digest(dgst)}
	}

	name, tag, _ := strings.CutLast(key, ":")

	return ocidir.Ref{Name: name, Tag: tag}
}

// inRepository reports whether the repository name is repo or nested below
// it.
func inRepository(name, repo string) bool {
	return name == repo || strings.HasPrefix(name, repo+"/")
}
