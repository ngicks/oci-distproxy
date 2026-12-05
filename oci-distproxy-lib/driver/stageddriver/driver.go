// Package stageddriver keeps the uploads in progress of a store on a local
// driver and sends only finished files to a remote driver.
//
// A path is local when its clean form is /.uploads, lies below /.uploads/,
// or has a base name of the form <target>.<26 characters A-Z2-7>.tmp. The last form is the
// temporary file of the alias copy of the export layouts and of the atomic
// PutContent of vrootdriver. Every other path is remote.
//
// The remote side then needs only reads and one PUT per finished file. A
// Move from a local path onto a remote path streams the local file to the
// remote with one PUT and removes the local file. This is the only way a
// file the registry wrote piece by piece reaches the remote.
//
// The routing fits the flat export layout, which keeps every upload below
// /.uploads and writes nothing else piece by piece. Below the modified-oci
// layout the ref directories would go remote. That layout lists them to
// answer the catalog and the tags list, and it deletes the files of a ref
// on a manifest or tag delete. A remote driver such as a plain file server
// can neither list nor delete, so New must only be used below the flat
// layout.
package stageddriver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
)

const driverName = "staged"

// Remote is the remote side of a staged store.
type Remote interface {
	storagedriver.StorageDriver
	PutFile(ctx context.Context, path string, r io.Reader, size int64) error
}

// New routes upload and temporary paths to local and every other path to remote.
//
// The caller owns the directory behind local. New creates nothing. The
// returned driver is safe for concurrent use when local and remote are.
func New(local storagedriver.StorageDriver, remote Remote) storagedriver.StorageDriver {
	return &driver{local: local, remote: remote}
}

type driver struct {
	local  storagedriver.StorageDriver
	remote Remote
}

func (d *driver) Name() string {
	return driverName
}

func (d *driver) GetContent(ctx context.Context, p string) ([]byte, error) {
	return d.route(p).GetContent(ctx, p)
}

func (d *driver) PutContent(ctx context.Context, p string, content []byte) error {
	return d.route(p).PutContent(ctx, p, content)
}

func (d *driver) Reader(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	return d.route(p).Reader(ctx, p, offset)
}

// Writer opens only local files. A remote file is sent whole, by PutContent
// or by a Move from a local file.
func (d *driver) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	if !isLocal(p) {
		return nil, unsupported("open writer", p)
	}

	return d.local.Writer(ctx, p, appendMode)
}

func (d *driver) Stat(ctx context.Context, p string) (storagedriver.FileInfo, error) {
	return d.route(p).Stat(ctx, p)
}

// List lists only local directories. The flat layout lists nothing but the
// upload directories, and a remote such as a file server cannot list.
func (d *driver) List(ctx context.Context, p string) ([]string, error) {
	if !isLocal(p) {
		return nil, storagedriver.ErrUnsupportedMethod{DriverName: driverName}
	}

	return d.local.List(ctx, p)
}

// Move moves a local file onto a local or a remote path. A remote file
// cannot be the source, because a remote may be unable to rename.
func (d *driver) Move(ctx context.Context, sourcePath, destPath string) error {
	switch {
	case !isLocal(sourcePath):
		return unsupported("move to "+destPath+" from", sourcePath)
	case isLocal(destPath):
		return d.local.Move(ctx, sourcePath, destPath)
	default:
		return d.publish(ctx, sourcePath, destPath)
	}
}

// Delete deletes only local paths. The flat layout deletes upload
// directories and temporary files, which are local. A blob delete through
// the registry API is a mark in memory and sends no Delete. A remote
// delete therefore means a caller this driver was not built for, and it
// fails instead of leaving the remote file in place silently.
func (d *driver) Delete(ctx context.Context, p string) error {
	if !isLocal(p) {
		return unsupported("delete", p)
	}

	return d.local.Delete(ctx, p)
}

// RedirectURL returns no URL. The flat layout hands no driver path to
// clients.
func (d *driver) RedirectURL(*http.Request, string) (string, error) {
	return "", nil
}

// Walk walks only local directories, for the same reason as List.
func (d *driver) Walk(
	ctx context.Context,
	p string,
	f storagedriver.WalkFn,
	options ...func(*storagedriver.WalkOptions),
) error {
	if !isLocal(p) {
		return storagedriver.ErrUnsupportedMethod{DriverName: driverName}
	}

	return d.local.Walk(ctx, p, f, options...)
}

// publish sends the local file src to the remote path dst with one PUT and
// then removes src. A failed PUT keeps src, so the registry can retry the
// upload.
func (d *driver) publish(ctx context.Context, src, dst string) error {
	fi, err := d.local.Stat(ctx, src)
	if err != nil {
		return passOrWrap("move to "+dst+" from", src, err)
	}

	if fi.IsDir() {
		return wrapErr("move to "+dst+" from", src, errors.New("source is a directory"))
	}

	r, err := d.local.Reader(ctx, src, 0)
	if err != nil {
		return passOrWrap("move to "+dst+" from", src, err)
	}

	putErr := d.remote.PutFile(ctx, dst, r, fi.Size())
	closeErr := r.Close()

	if putErr != nil {
		return wrapErr("move to "+dst+" from", src, putErr)
	}

	if closeErr != nil {
		return wrapErr("move to "+dst+" from", src, closeErr)
	}

	if err := d.local.Delete(ctx, src); err != nil {
		return wrapErr("remove after move to "+dst, src, err)
	}

	return nil
}

func (d *driver) route(p string) storagedriver.StorageDriver {
	if isLocal(p) {
		return d.local
	}

	return d.remote
}

// isLocal reports whether p is an upload path or a temporary file.
//
// p is classified by its clean form. A local driver over a directory
// resolves "." and ".." itself. Without the clean form,
// "/.uploads/../refset.json" would reach the stage directory instead of the
// remote.
func isLocal(p string) bool {
	p = path.Clean(p)

	if p == exportdriver.UploadsDir || strings.HasPrefix(p, exportdriver.UploadsDir+"/") {
		return true
	}

	_, ok := exportdriver.TempTarget(path.Base(p))

	return ok
}

func unsupported(op, p string) error {
	return wrapErr(op, p, fmt.Errorf("not supported on a remote path: %w", errors.ErrUnsupported))
}

// passOrWrap keeps a PathNotFoundError bare, because the layouts above
// type-switch on it.
func passOrWrap(op, p string, err error) error {
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
		return err
	}

	return wrapErr(op, p, err)
}

func wrapErr(op, p string, err error) error {
	return fmt.Errorf("stageddriver: %s %q: %w", op, p, err)
}
