// Package httpdriver implements a read-only distribution registry storage
// driver on top of a plain HTTP file server.
//
// The driver only sends GET and HEAD requests for known file names, so any
// static file server works as the backend: nginx or Apache serving files,
// python3 -m http.server, or object-storage static hosting.
package httpdriver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/base"
)

const driverName = "http"

// maxContentSize caps GetContent. The registry calls GetContent only for small
// files such as links, manifests and the store index, so a larger response
// means a misconfigured store and is rejected instead of being buffered.
const maxContentSize = 64 << 20

var _ storagedriver.StorageDriver = (*Driver)(nil)

// Driver implements storagedriver.StorageDriver with GET, HEAD and Range. It is
// read-only.
//
// Driver resolves the registry path /a/b to <base>/a/b. PutContent, Writer,
// Move and Delete return an error matching errors.ErrUnsupported. List and Walk
// return storagedriver.ErrUnsupportedMethod. None of them sends a request.
type Driver struct {
	baseEmbed
}

// baseEmbed keeps base.Base unexported while its methods are promoted to
// Driver. base.Base validates paths and offsets and tags errors with the
// driver name, the same way the built-in drivers are wrapped.
type baseEmbed struct {
	base.Base
}

// New returns a Driver that reads the store directory at baseUrl.
//
// baseUrl keeps its query and user info on every request. The query lets
// object-storage hosts that sign whole prefixes work. The client sends the
// user info as basic authentication, and error messages never contain it.
// A nil client selects a client owned by the Driver.
func New(baseUrl *url.URL, client *http.Client) *Driver {
	if client == nil {
		client = newDefaultClient()
	}

	root := *baseUrl
	root.Fragment, root.RawFragment = "", ""

	return &Driver{baseEmbed{base.Base{StorageDriver: &driver{root: &root, client: client}}}}
}

// PutContent always fails because the store is read-only over HTTP.
//
// The write methods are defined on Driver instead of the inner driver because
// base.Base converts unknown errors into storagedriver.Error. That type has no
// Unwrap method, so errors.Is would not find errors.ErrUnsupported through it.
func (d *Driver) PutContent(_ context.Context, subPath string, _ []byte) error {
	return readOnlyErr("put", subPath)
}

// Writer always fails because the store is read-only over HTTP.
func (d *Driver) Writer(
	_ context.Context,
	subPath string,
	_ bool,
) (storagedriver.FileWriter, error) {
	return nil, readOnlyErr("writer", subPath)
}

// Move always fails because the store is read-only over HTTP.
func (d *Driver) Move(_ context.Context, sourcePath string, _ string) error {
	return readOnlyErr("move", sourcePath)
}

// Delete always fails because the store is read-only over HTTP.
func (d *Driver) Delete(_ context.Context, subPath string) error {
	return readOnlyErr("delete", subPath)
}

type driver struct {
	root   *url.URL
	client *http.Client
}

func (d *driver) Name() string {
	return driverName
}

func (d *driver) GetContent(ctx context.Context, subPath string) ([]byte, error) {
	resp, err := d.send(ctx, "get", http.MethodGet, subPath, "")
	if err != nil {
		return nil, err
	}
	defer drainClose(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return nil, statusErr("get", subPath, resp)
	}

	if resp.ContentLength > maxContentSize {
		return nil, tooLargeErr(subPath)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, maxContentSize+1))
	if err != nil {
		return nil, wrapErr("get", subPath, err)
	}

	if len(b) > maxContentSize {
		return nil, tooLargeErr(subPath)
	}

	return b, nil
}

// Reader returns an empty reader for an offset at or past the end of the file.
// The storage driver test suite requires that, and the filesystem and S3
// drivers behave the same way.
func (d *driver) Reader(ctx context.Context, subPath string, offset int64) (io.ReadCloser, error) {
	var rangeHeader string
	if offset > 0 {
		rangeHeader = "bytes=" + strconv.FormatInt(offset, 10) + "-"
	}

	resp, err := d.send(ctx, "read", http.MethodGet, subPath, rangeHeader)
	if err != nil {
		return nil, err
	}

	switch {
	case resp.StatusCode == http.StatusOK && offset == 0:
		return resp.Body, nil
	case resp.StatusCode == http.StatusOK:
		return skipPrefix(subPath, resp, offset)
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		start, _, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != offset {
			_ = resp.Body.Close()

			return nil, wrapErr("read", subPath, fmt.Errorf(
				"partial response starts at Content-Range %q, want offset %d",
				resp.Header.Get("Content-Range"), offset,
			))
		}

		return resp.Body, nil
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		drainClose(resp.Body)

		return http.NoBody, nil
	default:
		defer drainClose(resp.Body)

		return nil, statusErr("read", subPath, resp)
	}
}

func (d *driver) Writer(
	_ context.Context,
	subPath string,
	_ bool,
) (storagedriver.FileWriter, error) {
	return nil, readOnlyErr("writer", subPath)
}

func (d *driver) PutContent(_ context.Context, subPath string, _ []byte) error {
	return readOnlyErr("put", subPath)
}

// Stat reports the size from the Content-Length of a HEAD response. Servers
// that omit Content-Length on HEAD get a second request (see sizeByGet).
func (d *driver) Stat(ctx context.Context, subPath string) (storagedriver.FileInfo, error) {
	resp, err := d.send(ctx, "stat", http.MethodHead, subPath, "")
	if err != nil {
		return nil, err
	}

	drainClose(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return nil, statusErr("stat", subPath, resp)
	}

	size := resp.ContentLength
	if size < 0 {
		size, err = d.sizeByGet(ctx, subPath)
		if err != nil {
			return nil, err
		}
	}

	var modTime time.Time
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		modTime = t
	}

	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path:    subPath,
		Size:    size,
		ModTime: modTime,
	}}, nil
}

// List is unsupported because a plain file server has no portable listing
// format. Scraping an HTML index would depend on the server software.
func (d *driver) List(context.Context, string) ([]string, error) {
	return nil, storagedriver.ErrUnsupportedMethod{DriverName: driverName}
}

func (d *driver) Move(_ context.Context, sourcePath string, _ string) error {
	return readOnlyErr("move", sourcePath)
}

func (d *driver) Delete(_ context.Context, subPath string) error {
	return readOnlyErr("delete", subPath)
}

// RedirectURL returns no URL. Store file names differ from the registry's
// blob paths, so the registry path cannot be handed to a client as is.
// Redirecting would also expose the store URL and its credentials.
func (d *driver) RedirectURL(*http.Request, string) (string, error) {
	return "", nil
}

// Walk is unsupported for the same reason as List.
func (d *driver) Walk(
	context.Context,
	string,
	storagedriver.WalkFn,
	...func(*storagedriver.WalkOptions),
) error {
	return storagedriver.ErrUnsupportedMethod{DriverName: driverName}
}

// skipPrefix serves an offset from a server that ignored the Range header and
// answered 200 with the whole file. Simple servers such as python3 -m
// http.server never support Range. Discarding the prefix costs bandwidth, and
// failing instead would break resumed blob downloads against those servers.
func skipPrefix(subPath string, resp *http.Response, offset int64) (io.ReadCloser, error) {
	if resp.ContentLength >= 0 && resp.ContentLength <= offset {
		_ = resp.Body.Close()

		return http.NoBody, nil
	}

	if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
		_ = resp.Body.Close()

		if errors.Is(err, io.EOF) {
			return http.NoBody, nil
		}

		return nil, wrapErr("read", subPath, err)
	}

	return resp.Body, nil
}

func readOnlyErr(op, subPath string) error {
	return wrapErr(
		op,
		subPath,
		fmt.Errorf("store is read-only over HTTP: %w", errors.ErrUnsupported),
	)
}

func tooLargeErr(subPath string) error {
	return wrapErr("get", subPath, fmt.Errorf("content exceeds %d bytes", maxContentSize))
}

func wrapErr(op, subPath string, err error) error {
	return fmt.Errorf("httpdriver: %s %q: %w", op, subPath, err)
}
