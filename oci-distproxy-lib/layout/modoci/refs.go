package modoci

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// refOf returns the ref a revision or tag path of the registry addresses.
func refOf(p registrypath.Path) ref {
	switch p.Kind {
	case registrypath.KindRevisionDir, registrypath.KindRevisionLink:
		return ref{name: p.Name, dgst: p.Digest}
	default:
		return ref{name: p.Name, tag: p.Tag}
	}
}

// readRefLink returns the digest text the registry keeps in the link file of
// the ref of p, and the file info of the ref's index.json.
//
// index.json is read before oci-layout because it is the commit point of the
// ref. A concurrent writer replaces oci-layout with identical content, so
// the order cannot mix two versions.
func (d *driver) readRefLink(
	ctx context.Context,
	p registrypath.Path,
) ([]byte, storagedriver.FileInfo, error) {
	r := refOf(p)

	fi, err := d.inner.Stat(ctx, r.indexFile())
	if err != nil {
		return nil, nil, d.wrapRef("stat", r, p, r.indexFile(), err)
	}

	index, err := d.inner.GetContent(ctx, r.indexFile())
	if err != nil {
		return nil, nil, d.wrapRef("read", r, p, r.indexFile(), err)
	}

	layout, err := d.inner.GetContent(ctx, r.layoutFile())
	if err != nil {
		// A delete removes index.json first, so a ref deleted since index.json
		// was read has none now and is missing.
		if exists, statErr := d.refExists(ctx, r); statErr == nil && !exists {
			return nil, nil, d.base.NotFound(p)
		}

		// A missing oci-layout beside an existing index.json is a broken ref,
		// not a missing one. Wrapping the PathNotFoundError would let callers
		// that unwrap, such as the write-once driver, take the ref as absent.
		return nil, nil, fmt.Errorf(
			"modoci: read ref %s: %w: %s: %v", r, errBrokenRef, r.layoutFile(), err,
		)
	}

	dir, err := ocidir.Decode(fold(layout, index))
	if err != nil {
		return nil, nil, fmt.Errorf("modoci: read ref %s at %s: %w", r, r.dir(), err)
	}

	desc, err := dir.Descriptor()
	if err != nil {
		return nil, nil, fmt.Errorf("modoci: read ref %s at %s: %w", r, r.indexFile(), err)
	}

	if r.dgst != "" && desc.Digest != r.dgst {
		return nil, nil, fmt.Errorf(
			"modoci: read ref %s at %s: index.json points at %s",
			r, r.indexFile(), desc.Digest,
		)
	}

	return []byte(desc.Digest.String()), fi, nil
}

// writeRefLink writes the ref of p for the manifest digest the registry
// links. oci-layout goes first and index.json last, so the ref exists only
// once both are complete.
func (d *driver) writeRefLink(ctx context.Context, p registrypath.Path, content []byte) error {
	r := refOf(p)

	unlock := d.refLocks.Lock(r.dir())
	defer unlock()

	dgst, err := digest.Parse(string(content))
	if err != nil {
		return fmt.Errorf("modoci: write ref %s: link content: %w", r, err)
	}

	if r.dgst != "" && dgst != r.dgst {
		return fmt.Errorf("modoci: write ref %s: link content names %s", r, dgst)
	}

	body, err := d.inner.GetContent(ctx, blobPath(dgst))
	if err != nil {
		return fmt.Errorf("modoci: write ref %s: read manifest %s: %w", r, blobPath(dgst), err)
	}

	dir, err := exportdriver.NewRefDir(body, dgst, r.tag)
	if err != nil {
		return fmt.Errorf("modoci: write ref %s: %w", r, err)
	}

	for _, f := range []struct {
		path  string
		value any
	}{
		{r.layoutFile(), dir.Layout},
		{r.indexFile(), dir.Index},
	} {
		b, err := json.Marshal(f.value)
		if err != nil {
			return fmt.Errorf("modoci: write ref %s: encode %s: %w", r, f.path, err)
		}

		if err := d.inner.PutContent(ctx, f.path, b); err != nil {
			return fmt.Errorf("modoci: write ref %s: %s: %w", r, f.path, err)
		}
	}

	return nil
}

// deleteRef removes index.json first, so a failure halfway leaves no ref
// behind. A directory left without index.json is removed as well.
//
// A write and a delete of one ref run one at a time. Interleaved, the
// directory removal could take the oci-layout of the write, and the
// index.json of the write would then leave a broken ref.
func (d *driver) deleteRef(ctx context.Context, p registrypath.Path) error {
	r := refOf(p)

	unlock := d.refLocks.Lock(r.dir())
	defer unlock()

	err := d.inner.Delete(ctx, r.indexFile())
	if err != nil && !exportdriver.IsNotFound(err) {
		return d.wrapRef("delete", r, p, r.indexFile(), err)
	}

	if dirErr := d.inner.Delete(ctx, r.dir()); dirErr != nil && !exportdriver.IsNotFound(dirErr) {
		return d.wrapRef("delete", r, p, r.dir(), dirErr)
	}

	if err != nil {
		return d.base.NotFound(p)
	}

	return nil
}

// refExists reports whether the ref of p has its index.json.
func (d *driver) refExists(ctx context.Context, r ref) (bool, error) {
	_, err := d.inner.Stat(ctx, r.indexFile())

	switch {
	case err == nil:
		return true, nil
	case exportdriver.IsNotFound(err):
		return false, nil
	default:
		return false, fmt.Errorf("modoci: stat ref %s: %s: %w", r, r.indexFile(), err)
	}
}

// errBrokenRef reports a ref whose index.json exists without its oci-layout.
var errBrokenRef = errors.New("broken ref")

// fold builds the form ocidir.Decode takes from the two files of a ref.
func fold(layout, index []byte) []byte {
	var b bytes.Buffer

	b.WriteString(`{"oci-layout":`)
	b.Write(bytes.TrimSpace(layout))
	b.WriteString(`,"index.json":`)
	b.Write(bytes.TrimSpace(index))
	b.WriteString(`}`)

	return b.Bytes()
}
