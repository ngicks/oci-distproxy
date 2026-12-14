// Package vrootdriver implements the distribution registry storage driver on
// top of a vroot file system.
package vrootdriver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/base"
	"github.com/ngicks/go-fsys-helper/vroot"
)

const driverName = "vroot"

var _ storagedriver.StorageDriver = (*Driver)(nil)

// Driver implements storagedriver.StorageDriver.
//
// Driver stores the registry path /a/b at a/b relative to the root of the
// wrapped vroot.Fs.
type Driver struct {
	baseEmbed
}

// baseEmbed keeps base.Base unexported while its methods are promoted to
// Driver. base.Base validates paths and offsets and tags errors with the
// driver name, the same way the built-in drivers are wrapped.
type baseEmbed struct {
	base.Base
}

// New returns a Driver that stores registry content in fsys.
//
// A read-only fsys makes every mutating method return an error.
func New(fsys vroot.Fs[vroot.File], opts ...Option) *Driver {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	return &Driver{baseEmbed{base.Base{StorageDriver: &driver{
		fsys:            fsys,
		writeBufferSize: o.writeBufferSize,
	}}}}
}

// Option configures a Driver.
type Option func(*options)

// WithWriteBufferSize sets the size of the buffer of each writer of the
// Driver. Without it, or with a size of 0 or less, the buffer has the size of
// bufio.NewWriter.
//
// The registry writes a blob in small pieces. A file system whose every
// write costs a round trip, such as one over SFTP, gets the pieces in large
// writes through a large buffer, and may send the parts of one write at
// once.
func WithWriteBufferSize(size int) Option {
	return func(o *options) { o.writeBufferSize = size }
}

type options struct {
	writeBufferSize int
}

type driver struct {
	fsys            vroot.Fs[vroot.File]
	writeBufferSize int
}

func (d *driver) Name() string {
	return driverName
}

func (d *driver) GetContent(_ context.Context, subPath string) ([]byte, error) {
	b, err := vroot.ReadFile(d.fsys, fsPath(subPath))
	if err != nil {
		return nil, mapErr("read", subPath, err)
	}

	return b, nil
}

// PutContent writes content to a temporary sibling first and renames it over
// subPath so readers never observe a partially written file.
func (d *driver) PutContent(ctx context.Context, subPath string, content []byte) error {
	tempPath := subPath + "." + rand.Text() + ".tmp"

	w, err := d.Writer(ctx, tempPath, false)
	if err != nil {
		return err
	}

	_, err = io.Copy(w, bytes.NewReader(content))
	if err == nil {
		err = w.Commit(ctx)
	}

	if err != nil {
		return errors.Join(err, w.Cancel(ctx))
	}

	if err := w.Close(); err != nil {
		return errors.Join(err, d.removeTemp(tempPath))
	}

	if err := d.fsys.Rename(fsPath(tempPath), fsPath(subPath)); err != nil {
		return errors.Join(mapErr("rename", subPath, err), d.removeTemp(tempPath))
	}

	return nil
}

func (d *driver) Reader(_ context.Context, subPath string, offset int64) (io.ReadCloser, error) {
	f, err := d.fsys.Open(fsPath(subPath))
	if err != nil {
		return nil, mapErr("open", subPath, err)
	}

	pos, err := f.Seek(offset, io.SeekStart)
	if err != nil {
		_ = f.Close()
		return nil, mapErr("seek", subPath, err)
	}

	if pos < offset {
		_ = f.Close()

		return nil, storagedriver.InvalidOffsetError{
			Path:       subPath,
			Offset:     offset,
			DriverName: driverName,
		}
	}

	return f, nil
}

func (d *driver) Writer(
	_ context.Context,
	subPath string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	name := fsPath(subPath)

	if err := d.fsys.MkdirAll(filepath.Dir(name), 0o777); err != nil {
		return nil, mapErr("mkdir", subPath, err)
	}

	flag := os.O_WRONLY | os.O_CREATE
	if !appendMode {
		flag |= os.O_TRUNC
	}

	f, err := d.fsys.OpenFile(name, flag, 0o666)
	if err != nil {
		return nil, mapErr("open", subPath, err)
	}

	var size int64

	if appendMode {
		// O_APPEND is avoided because file systems without an OS descriptor
		// may not honor it; seeking to the end gives the same write position.
		size, err = f.Seek(0, io.SeekEnd)
		if err != nil {
			_ = f.Close()
			return nil, mapErr("seek", subPath, err)
		}
	}

	return &fileWriter{
		fsys:    d.fsys,
		subPath: subPath,
		file:    f,
		bw:      d.newBufWriter(f),
		size:    size,
	}, nil
}

func (d *driver) newBufWriter(f vroot.File) *bufio.Writer {
	if d.writeBufferSize > 0 {
		return bufio.NewWriterSize(f, d.writeBufferSize)
	}

	return bufio.NewWriter(f)
}

func (d *driver) Stat(_ context.Context, subPath string) (storagedriver.FileInfo, error) {
	fi, err := d.fsys.Stat(fsPath(subPath))
	if err != nil {
		return nil, mapErr("stat", subPath, err)
	}

	return fileInfo{FileInfo: fi, path: subPath}, nil
}

func (d *driver) List(_ context.Context, subPath string) ([]string, error) {
	entries, err := vroot.ReadDir(d.fsys, fsPath(subPath))
	if err != nil {
		return nil, mapErr("list", subPath, err)
	}

	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, path.Join(subPath, e.Name()))
	}

	return keys, nil
}

func (d *driver) Move(_ context.Context, sourcePath string, destPath string) error {
	source := fsPath(sourcePath)
	dest := fsPath(destPath)

	if _, err := d.fsys.Stat(source); err != nil {
		return mapErr("move", sourcePath, err)
	}

	if err := d.fsys.MkdirAll(filepath.Dir(dest), 0o777); err != nil {
		return mapErr("mkdir", destPath, err)
	}

	if err := d.fsys.Rename(source, dest); err != nil {
		return mapErr("move", sourcePath, err)
	}

	return nil
}

func (d *driver) Delete(_ context.Context, subPath string) error {
	name := fsPath(subPath)

	if _, err := d.fsys.Stat(name); err != nil {
		return mapErr("delete", subPath, err)
	}

	if err := d.fsys.RemoveAll(name); err != nil {
		return mapErr("delete", subPath, err)
	}

	return nil
}

// RedirectURL returns no URL because content lives behind the vroot.Fs and has
// no address a client could fetch directly.
func (d *driver) RedirectURL(*http.Request, string) (string, error) {
	return "", nil
}

func (d *driver) Walk(
	ctx context.Context,
	subPath string,
	f storagedriver.WalkFn,
	options ...func(*storagedriver.WalkOptions),
) error {
	return storagedriver.WalkFallback(ctx, d, subPath, f, options...)
}

func (d *driver) removeTemp(tempPath string) error {
	if err := d.fsys.Remove(fsPath(tempPath)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return mapErr("remove", tempPath, err)
	}

	return nil
}

// fsPath converts a registry path such as /docker/registry/v2 into a path
// relative to the root of the vroot.Fs.
func fsPath(subPath string) string {
	rel := strings.TrimLeft(subPath, "/")
	if rel == "" {
		return "."
	}

	return filepath.FromSlash(rel)
}

func mapErr(op, subPath string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return storagedriver.PathNotFoundError{Path: subPath, DriverName: driverName}
	}

	return fmt.Errorf("vrootdriver: %s %q: %w", op, subPath, err)
}

type fileInfo struct {
	fs.FileInfo
	path string
}

func (fi fileInfo) Path() string {
	return fi.path
}

func (fi fileInfo) Size() int64 {
	if fi.IsDir() {
		return 0
	}

	return fi.FileInfo.Size()
}
