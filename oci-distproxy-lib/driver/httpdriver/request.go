package httpdriver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

// send issues one request for subPath and maps the responses that mean
// "no such file" to storagedriver.PathNotFoundError. The caller owns the body
// of the returned response.
func (d *driver) send(
	ctx context.Context,
	op, method, subPath, rangeHeader string,
) (*http.Response, error) {
	u, err := d.resolve(subPath)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, requestErr(op, method, subPath, u, err)
	}

	// Transparent gzip would make Content-Length describe the compressed
	// stream and would hide byte offsets, so every request asks for the raw
	// file.
	req.Header.Set("Accept-Encoding", "identity")

	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, requestErr(op, method, subPath, u, err)
	}

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone ||
		redirectedToDirectory(u, resp) {
		drainClose(resp.Body)

		return nil, storagedriver.PathNotFoundError{Path: subPath, DriverName: driverName}
	}

	return resp, nil
}

// resolve appends subPath to the store URL segment by segment.
//
// url.URL.JoinPath is not used because it resolves dot segments, and
// storagedriver.PathRegexp accepts /../x. Such a path would leave the store
// directory, so it is rejected here.
func (d *driver) resolve(subPath string) (*url.URL, error) {
	var b strings.Builder

	b.WriteString(strings.TrimSuffix(d.root.EscapedPath(), "/"))

	for seg := range strings.SplitSeq(strings.TrimPrefix(subPath, "/"), "/") {
		if seg == "." || seg == ".." {
			return nil, storagedriver.InvalidPathError{Path: subPath, DriverName: driverName}
		}

		b.WriteByte('/')
		b.WriteString(url.PathEscape(seg))
	}

	escaped := b.String()

	unescaped, err := url.PathUnescape(escaped)
	if err != nil {
		return nil, wrapErr("resolve", subPath, err)
	}

	u := *d.root
	u.Path, u.RawPath = unescaped, escaped

	return &u, nil
}

// sizeByGet finds the size of a file whose HEAD response had no
// Content-Length. A one-byte range request reports the total size in
// Content-Range. A server without Range support answers with the whole file,
// and counting its body is the only remaining way to learn the size.
func (d *driver) sizeByGet(ctx context.Context, subPath string) (int64, error) {
	resp, err := d.send(ctx, "stat", http.MethodGet, subPath, "bytes=0-0")
	if err != nil {
		return 0, err
	}
	defer drainClose(resp.Body)

	switch resp.StatusCode {
	case http.StatusPartialContent:
		if _, total, ok := parseContentRange(resp.Header.Get("Content-Range")); ok && total >= 0 {
			return total, nil
		}

		return 0, wrapErr("stat", subPath, fmt.Errorf(
			"no total size in Content-Range %q", resp.Header.Get("Content-Range"),
		))
	case http.StatusRequestedRangeNotSatisfiable:
		// The first byte does not exist, so the file is empty.
		if _, total, ok := parseContentRange(resp.Header.Get("Content-Range")); ok && total >= 0 {
			return total, nil
		}

		return 0, nil
	case http.StatusOK:
		if resp.ContentLength >= 0 {
			return resp.ContentLength, nil
		}

		n, err := io.Copy(io.Discard, resp.Body)
		if err != nil {
			return 0, wrapErr("stat", subPath, err)
		}

		return n, nil
	default:
		return 0, statusErr("stat", subPath, resp)
	}
}

// redirectedToDirectory reports whether a request for a file ended at a
// directory URL. Redirects are otherwise followed, since CDNs and object
// storage use them. A file server redirects /name to /name/ when name is a
// directory, and the listing that follows is not the requested file.
func redirectedToDirectory(requested *url.URL, resp *http.Response) bool {
	if resp.Request == nil || resp.Request.URL == nil {
		return false
	}

	final := resp.Request.URL.Path

	return !strings.HasSuffix(requested.Path, "/") && strings.HasSuffix(final, "/")
}

// requestErr replaces the URL of a *url.Error with a redacted one. Its text
// carries the full URL, which may hold a user name, a password or a signed
// query.
func requestErr(op, method, subPath string, u *url.URL, err error) error {
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}

	return wrapErr(op, subPath, fmt.Errorf("%s %s: %w", method, redact(u), err))
}

func statusErr(op, subPath string, resp *http.Response) error {
	method, target := "", ""
	if resp.Request != nil && resp.Request.URL != nil {
		method, target = resp.Request.Method, redact(resp.Request.URL)
	}

	return wrapErr(
		op,
		subPath,
		fmt.Errorf("%s %s: unexpected status %s", method, target, resp.Status),
	)
}

// redact drops user info and the query, which may hold credentials or
// signatures.
func redact(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
}

// parseContentRange parses "bytes <first>-<last>/<total>" and
// "bytes */<total>". start is -1 for the latter and total is -1 for an unknown
// total.
func parseContentRange(v string) (start, total int64, ok bool) {
	rest, found := strings.CutPrefix(v, "bytes ")
	if !found {
		return 0, 0, false
	}

	rng, size, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, false
	}

	total = -1

	if size != "*" {
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil {
			return 0, 0, false
		}

		total = n
	}

	if rng == "*" {
		return -1, total, true
	}

	first, _, found := strings.Cut(rng, "-")
	if !found {
		return 0, 0, false
	}

	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		return 0, 0, false
	}

	return start, total, true
}

// drainClose reads a bounded amount before closing so that the connection can
// be reused for small bodies. A large remainder is abandoned instead, because
// reading it would cost more than a new connection.
func drainClose(body io.ReadCloser) {
	_, _ = io.CopyN(io.Discard, body, 64<<10)
	_ = body.Close()
}

// newDefaultClient returns a client with per-phase timeouts. http.Client.Timeout
// stays zero because it bounds the whole transfer and would abort a multi-GB
// blob stream. A stalled body is stopped by the request context instead.
// http.DefaultTransport is not cloned so that changes other code makes to it
// do not leak into the driver.
func newDefaultClient() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}

	return &http.Client{
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DialContext:       dialer.DialContext,
			ForceAttemptHTTP2: true,
			MaxIdleConns:      100,
			// The registry fetches many files from the same host at once, and
			// the default of 2 idle connections per host forces reconnects.
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			ExpectContinueTimeout: time.Second,
		},
	}
}
