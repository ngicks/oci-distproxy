package writeonce

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

const (
	// blobsRoot and repositoriesRoot are where the registry keeps blob data
	// and repositories when its storage has no root directory configured,
	// which is how the server runs it.
	blobsRoot        = "/docker/registry/v2/blobs/"
	repositoriesRoot = "/docker/registry/v2/repositories/"

	uploadsSegment = "_uploads"

	lockStripes = 64
)

type driver struct {
	inner storagedriver.StorageDriver
	locks *pathLocks
}

func (d *driver) Name() string {
	return d.inner.Name()
}

func (d *driver) GetContent(ctx context.Context, p string) ([]byte, error) {
	return d.inner.GetContent(ctx, p)
}

func (d *driver) PutContent(ctx context.Context, p string, content []byte) error {
	if isUpload(p) {
		return d.inner.PutContent(ctx, p, content)
	}

	unlock := d.locks.lock(p)
	defer unlock()

	existing, err := d.inner.GetContent(ctx, p)

	switch {
	case err == nil:
		if bytes.Equal(existing, content) {
			return nil
		}

		return fmt.Errorf("writeonce: put content %q: %w", p, ErrExists)
	case isNotFound(err):
		return d.inner.PutContent(ctx, p, content)
	default:
		return err
	}
}

func (d *driver) Reader(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	return d.inner.Reader(ctx, p, offset)
}

func (d *driver) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	if isUpload(p) {
		return d.inner.Writer(ctx, p, appendMode)
	}

	unlock := d.locks.lock(p)
	defer unlock()

	_, err := d.inner.Stat(ctx, p)

	switch {
	case err == nil:
		return nil, fmt.Errorf("writeonce: open writer %q: %w", p, ErrExists)
	case isNotFound(err):
		return d.inner.Writer(ctx, p, appendMode)
	default:
		return nil, err
	}
}

func (d *driver) Stat(ctx context.Context, p string) (storagedriver.FileInfo, error) {
	return d.inner.Stat(ctx, p)
}

func (d *driver) List(ctx context.Context, p string) ([]string, error) {
	return d.inner.List(ctx, p)
}

func (d *driver) Move(ctx context.Context, sourcePath, destPath string) error {
	if isUpload(destPath) {
		return d.inner.Move(ctx, sourcePath, destPath)
	}

	unlock := d.locks.lock(destPath)
	defer unlock()

	_, err := d.inner.Stat(ctx, destPath)

	switch {
	case err == nil:
		if isBlobData(destPath) {
			return nil
		}

		return fmt.Errorf("writeonce: move %q to %q: %w", sourcePath, destPath, ErrExists)
	case isNotFound(err):
		return d.inner.Move(ctx, sourcePath, destPath)
	default:
		return err
	}
}

func (d *driver) Delete(ctx context.Context, p string) error {
	return d.inner.Delete(ctx, p)
}

func (d *driver) RedirectURL(r *http.Request, p string) (string, error) {
	return d.inner.RedirectURL(r, p)
}

func (d *driver) Walk(
	ctx context.Context,
	p string,
	f storagedriver.WalkFn,
	options ...func(*storagedriver.WalkOptions),
) error {
	return d.inner.Walk(ctx, p, f, options...)
}

// pathLocks serializes the check and the write of one path. A fixed set of
// stripes bounds the memory without tracking which paths are in use, at the
// cost of serializing unrelated paths that share a stripe. A caller holds at
// most one stripe at a time, so stripes cannot deadlock.
//
// No golang.org/x/sync primitive covers a lock per key. singleflight would
// hand the first caller's result to a concurrent caller with different
// content, which must fail with ErrExists instead. A semaphore per stripe
// would only add a context-aware acquire. The work under a stripe is one
// check followed by one write, open or rename, so waiting for it is short.
type pathLocks struct {
	seed    maphash.Seed
	stripes [lockStripes]sync.Mutex
}

func newPathLocks() *pathLocks {
	return &pathLocks{seed: maphash.MakeSeed()}
}

func (l *pathLocks) lock(p string) (unlock func()) {
	m := &l.stripes[maphash.String(l.seed, p)%lockStripes]
	m.Lock()

	return m.Unlock
}

// isUpload reports whether p lies in the upload directory of a repository.
// Repository name components cannot start with an underscore, so the first
// such segment below the repositories root ends the name and names the
// directory. Later segments may be tags, which can start with an underscore,
// so a tag named _uploads must not match.
func isUpload(p string) bool {
	rest, ok := strings.CutPrefix(p, repositoriesRoot)
	if !ok {
		return false
	}

	for seg := range strings.SplitSeq(rest, "/") {
		if strings.HasPrefix(seg, "_") {
			return seg == uploadsSegment
		}
	}

	return false
}

func isBlobData(p string) bool {
	return strings.HasPrefix(p, blobsRoot) && path.Base(p) == "data"
}

func isNotFound(err error) bool {
	_, ok := errors.AsType[storagedriver.PathNotFoundError](err)
	return ok
}
