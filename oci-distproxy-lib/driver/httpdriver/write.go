package httpdriver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

// Option configures a Driver.
type Option func(*options)

// WithWrite turns PutContent and PutFile on.
func WithWrite() Option {
	return func(o *options) { o.write = true }
}

type options struct {
	write bool
}

// PutContent sends content with one PUT when the Driver was built with
// WithWrite, and fails without a request otherwise. A file that the server
// stores with the wrong size stays in place.
//
// The write methods are defined on Driver instead of the inner driver because
// base.Base converts unknown errors into storagedriver.Error. That type has no
// Unwrap method, so errors.Is would not find errors.ErrUnsupported through it.
func (d *Driver) PutContent(ctx context.Context, subPath string, content []byte) error {
	if !d.write {
		return readOnlyErr("put", subPath)
	}

	return d.inner.put(ctx, subPath, bytes.NewReader(content), int64(len(content)), false)
}

// PutFile sends the content of r with one PUT.
//
// size must be the number of bytes r yields. The body is streamed and never
// held in memory, so the request cannot be replayed and a failed PUT is not
// retried. A file that the server stores with the wrong size is deleted
// once, best effort, also after a failed PUT. PutFile fails without a request
// unless the Driver was built with WithWrite.
func (d *Driver) PutFile(ctx context.Context, subPath string, r io.Reader, size int64) error {
	if !d.write {
		return readOnlyErr("put", subPath)
	}

	// The wrapper hides the concrete type of r. http.NewRequest recognizes a
	// few in-memory readers and makes them replayable, which a stream is not.
	return d.inner.put(ctx, subPath, io.NopCloser(r), size, true)
}

// put sends body with one PUT and checks the size the server then reports.
//
// body yields exactly size bytes. deleteTruncated selects the cleanup of
// checkSize and of removePartial. The path is validated here because the
// write methods bypass base.Base, which validates the paths of every other
// method.
func (d *driver) put(
	ctx context.Context, subPath string, body io.Reader, size int64, deleteTruncated bool,
) error {
	if !storagedriver.PathRegexp.MatchString(subPath) {
		return storagedriver.InvalidPathError{Path: subPath, DriverName: driverName}
	}

	if size < 0 {
		return wrapErr("put", subPath, fmt.Errorf("negative size %d", size))
	}

	u, err := d.resolve(subPath)
	if err != nil {
		return err
	}

	// A non-nil body with ContentLength 0 would be sent as chunked with an
	// unknown length.
	if size == 0 {
		body = http.NoBody
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), body)
	if err != nil {
		return requestErr("put", http.MethodPut, subPath, u, err)
	}

	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := d.client.Do(req)
	if err != nil {
		if deleteTruncated {
			d.removePartial(ctx, subPath, size)
		}

		return requestErr("put", http.MethodPut, subPath, u, err)
	}

	drainClose(resp.Body)

	// The client follows 301, 302 and 303 with a GET, whose 200 says nothing
	// about the upload. The server that redirected stored nothing.
	if resp.Request != nil && resp.Request.Method != http.MethodPut {
		return wrapErr("put", subPath, fmt.Errorf(
			"PUT %s: redirected to %s %s", redact(u), resp.Request.Method, redact(resp.Request.URL),
		))
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
	default:
		if deleteTruncated {
			d.removePartial(ctx, subPath, size)
		}

		return statusErr("put", subPath, resp)
	}

	return d.checkSize(ctx, subPath, redact(u), size, deleteTruncated)
}

// removePartial deletes the file at subPath once, best effort, when it
// exists with another size than size.
//
// A server that writes a PUT in place may keep the part of the body it
// received before the transfer broke or before it answered with an error.
// The registry would take that file as a finished blob, as checkSize
// explains. A file of the full size stays, because it may be a complete
// copy of an earlier PUT.
func (d *driver) removePartial(ctx context.Context, subPath string, size int64) {
	ctx, cancel := cleanupContext(ctx)
	defer cancel()

	fi, err := d.Stat(ctx, subPath)
	if err != nil || fi.Size() == size {
		return
	}

	d.deleteBestEffort(ctx, subPath)
}

// checkSize compares the size of the stored file with the size sent.
//
// A server that writes a PUT in place can keep a truncated file when the
// transfer breaks, and still answer with success. A mismatch therefore fails
// the write.
//
// With deleteTruncated, a mismatch also sends one DELETE of the file. PutFile
// asks for it because the registry takes an existing blob file as a finished
// upload and never writes it again, so a truncated blob would stay broken. The
// DELETE is best effort: a file server is not required to support it, and the
// error of the write is the same either way. checkSize and removePartial send
// the only DELETE requests of the driver.
//
// PutContent keeps a truncated file. It writes small files such as the store
// index, and a missing store index reads as an empty store. A truncated one
// fails to decode at the next start, which reports the damage instead of
// hiding the content.
func (d *driver) checkSize(
	ctx context.Context, subPath, target string, size int64, deleteTruncated bool,
) error {
	fi, err := d.Stat(ctx, subPath)
	if err != nil {
		if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
			return wrapErr("put", subPath, fmt.Errorf("PUT %s: file is missing afterwards", target))
		}

		return wrapErr("put", subPath, fmt.Errorf("check size: %w", err))
	}

	if fi.Size() == size {
		return nil
	}

	if deleteTruncated {
		ctx, cancel := cleanupContext(ctx)
		defer cancel()

		d.deleteBestEffort(ctx, subPath)
	}

	return wrapErr("put", subPath, fmt.Errorf(
		"PUT %s: file server stored %d bytes, sent %d bytes", target, fi.Size(), size,
	))
}

// deleteBestEffort sends one DELETE of subPath. The caller passes a context
// from cleanupContext.
func (d *driver) deleteBestEffort(ctx context.Context, subPath string) {
	resp, err := d.send(ctx, "delete", http.MethodDelete, subPath, "")
	if err == nil {
		drainClose(resp.Body)
	}
}

// cleanupContext keeps the values of ctx and drops its cancellation. A PUT
// often fails because ctx ended, and the cleanup of a partial file must
// still reach the server then. The timeout bounds a server that hangs.
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

const cleanupTimeout = 30 * time.Second
