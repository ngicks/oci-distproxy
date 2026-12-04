package flat

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

const driverName = "flat"

// New returns a driver that takes the storage paths of the registry and
// stores through inner in the flat layout.
//
// New reads refset.json once and keeps it in memory as the authority over
// the refs and referrers of the store. A missing refset.json is an empty
// store. New fails when refset.json cannot be read or decoded, which
// includes a ref of an unknown imageLayoutVersion. The warnings report what
// the decode kept without knowing it, such as unknown top-level keys. New
// writes nothing.
//
// The driver is safe for concurrent use. It rewrites refset.json from its
// memory on every change, so one driver value of one process must be the
// only writer of a store.
func New(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	opts ...Option,
) (storagedriver.StorageDriver, []error, error) {
	s, warnings, err := loadState(ctx, inner)
	if err != nil {
		return nil, nil, err
	}

	d := &driver{
		inner: inner,
		base: exportdriver.NewBase(
			inner, driverName, "flat", blobPath, exportdriver.NewOptions(opts...),
		),
		state: s,
	}

	return d, warnings, nil
}

// Option configures the driver.
type Option = exportdriver.Option

// WithLogger sets the logger of the warnings of the driver. Nil discards
// them.
func WithLogger(l *slog.Logger) Option {
	return exportdriver.WithLogger(l)
}

type driver struct {
	inner storagedriver.StorageDriver
	base  exportdriver.Base
	state *state
}

func (d *driver) Name() string {
	return driverName
}

func (d *driver) GetContent(ctx context.Context, p string) ([]byte, error) {
	parsed := rp.Parse(p)

	switch parsed.Kind {
	case rp.KindLayerLink:
		b, _, err := d.base.ReadLayerLink(ctx, parsed)
		return b, err
	case rp.KindRevisionLink, rp.KindTagCurrentLink:
		return d.readRefLink(parsed)
	case rp.KindReferrerLink:
		return d.readReferrerLink(parsed)
	}

	lp, ok := passthrough(parsed)
	if !ok {
		return nil, storagedriver.PathNotFoundError{Path: p, DriverName: driverName}
	}

	b, err := d.inner.GetContent(ctx, lp)
	if err != nil {
		return nil, d.base.Wrap("read", parsed, lp, err)
	}

	return b, nil
}

func (d *driver) PutContent(ctx context.Context, p string, content []byte) error {
	parsed := rp.Parse(p)

	switch parsed.Kind {
	case rp.KindLayerLink:
		return d.base.WriteLayerLink(ctx, parsed, content)
	case rp.KindRevisionLink, rp.KindTagCurrentLink:
		return d.writeRefLink(ctx, parsed, content)
	case rp.KindReferrerLink:
		return d.writeReferrerLink(ctx, parsed, content)
	case rp.KindTagIndex:
		// The layout keeps no tag history. Only the offline garbage
		// collector of the registry reads it.
		return nil
	}

	lp, ok := passthrough(parsed)
	if !ok {
		return unsupported("put content", p)
	}

	if err := d.inner.PutContent(ctx, lp, content); err != nil {
		return d.base.Wrap("put content", parsed, lp, err)
	}

	return nil
}

func (d *driver) Reader(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	parsed := rp.Parse(p)

	if lp, ok := passthrough(parsed); ok {
		r, err := d.inner.Reader(ctx, lp, offset)
		if err != nil {
			return nil, d.base.Wrap("open", parsed, lp, err)
		}

		return r, nil
	}

	content, err := d.GetContent(ctx, p)
	if err != nil {
		return nil, err
	}

	if offset < 0 || offset > int64(len(content)) {
		return nil, storagedriver.InvalidOffsetError{
			Path:       p,
			Offset:     offset,
			DriverName: driverName,
		}
	}

	return io.NopCloser(bytes.NewReader(content[offset:])), nil
}

func (d *driver) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	parsed := rp.Parse(p)

	lp, ok := passthrough(parsed)
	if !ok {
		return nil, unsupported("open writer", p)
	}

	w, err := d.inner.Writer(ctx, lp, appendMode)
	if err != nil {
		return nil, d.base.Wrap("open writer", parsed, lp, err)
	}

	return w, nil
}

func (d *driver) Stat(ctx context.Context, p string) (storagedriver.FileInfo, error) {
	return d.stat(ctx, p, rp.Parse(p))
}

func (d *driver) List(ctx context.Context, p string) ([]string, error) {
	return d.list(ctx, p, rp.Parse(p))
}

func (d *driver) Move(ctx context.Context, sourcePath, destPath string) error {
	source := rp.Parse(sourcePath)
	dest := rp.Parse(destPath)

	sourceLp, sourceOk := passthrough(source)
	destLp, destOk := passthrough(dest)

	if !sourceOk || !destOk {
		return unsupported("move "+sourcePath+" to", destPath)
	}

	if err := d.inner.Move(ctx, sourceLp, destLp); err != nil {
		return d.base.Wrap("move to "+destLp, source, sourceLp, err)
	}

	return nil
}

func (d *driver) Delete(ctx context.Context, p string) error {
	parsed := rp.Parse(p)

	switch parsed.Kind {
	case rp.KindLayerLink, rp.KindLayerDir:
		return d.base.DeleteLayerLink(ctx, parsed)
	case rp.KindRevisionLink, rp.KindRevisionDir,
		rp.KindTagDir, rp.KindTagCurrentDir, rp.KindTagCurrentLink:
		return d.deleteRef(ctx, parsed)
	case rp.KindReferrers, rp.KindReferrerSubject, rp.KindReferrerDir:
		return d.deleteReferrers(ctx, parsed)
	case rp.KindTagIndex:
		return d.base.NotFound(parsed)
	case rp.KindRepository:
		return d.deleteRepository(ctx, parsed)
	}

	lp, ok := deletable(parsed)
	if !ok {
		return unsupported("delete", p)
	}

	if err := d.inner.Delete(ctx, lp); err != nil {
		return d.base.Wrap("delete", parsed, lp, err)
	}

	return nil
}

// RedirectURL returns no URL. Clients reach the store only through the
// server.
func (d *driver) RedirectURL(*http.Request, string) (string, error) {
	return "", nil
}

// Walk walks the directories that List and Stat synthesize, so the catalog
// and the tags list see the registry layout they expect without a listing
// of the inner driver.
func (d *driver) Walk(
	ctx context.Context,
	p string,
	f storagedriver.WalkFn,
	options ...func(*storagedriver.WalkOptions),
) error {
	return storagedriver.WalkFallback(ctx, d, p, f, options...)
}

// passthrough returns the layout path of a registry file whose content the
// layout stores unchanged.
func passthrough(p rp.Path) (string, bool) {
	switch p.Kind {
	case rp.KindBlobData:
		return blobPath(p.Digest), true
	case rp.KindUpload:
		return exportdriver.UploadPath(p.Name, p.UploadId, p.Rest), true
	default:
		return "", false
	}
}

// deletable returns the layout path that a delete of the registry path p
// removes, for the paths that map onto one file or directory.
func deletable(p rp.Path) (string, bool) {
	switch p.Kind {
	case rp.KindBlobDir:
		return blobPath(p.Digest), true
	case rp.KindUploads:
		return exportdriver.RepositoryUploads(p.Name), true
	default:
		return passthrough(p)
	}
}

// refSetPath is the file of the refs and referrers of the store.
const refSetPath = "/refset.json"

// blobPath names a blob <alg>_<hex> at the store root. Neither the names of
// the registered algorithms nor hex contain an underscore, and no other
// file of the layout has one.
func blobPath(dgst digest.Digest) string {
	return "/" + dgst.Algorithm().String() + "_" + dgst.Encoded()
}
