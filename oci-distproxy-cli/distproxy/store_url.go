package distproxy

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// openUrlStore opens a flat store on a plain HTTP file server. Such a server
// takes no writes and lists no directories, so the store is read-only and
// only the flat layout works: it finds every file by a known name.
func openUrlStore(raw string, layout exportlayout.Layout) (openedStore, error) {
	// The parse error quotes the input, which may hold a password, so it is
	// not wrapped.
	u, err := url.Parse(raw)
	if err != nil {
		return openedStore{}, errors.New("store url: not a valid url")
	}

	// A url without an authority keeps whatever follows the scheme in Opaque
	// or Path. user:password@host parses the user name as the scheme, and
	// http:/user:password@host puts the password in Path. No part of such a
	// url is shown.
	if u.Opaque != "" || u.Host == "" {
		return openedStore{}, errors.New(
			"store url: not a valid url: want http://<host>/<path> or https://<host>/<path>",
		)
	}

	location := fmt.Sprintf("store url %q", redactUrl(u))

	if u.Scheme != "http" && u.Scheme != "https" {
		return openedStore{}, fmt.Errorf(
			"%s: unsupported scheme %q: want http or https",
			location, u.Scheme,
		)
	}

	if layout != exportlayout.Flat {
		return openedStore{}, fmt.Errorf(
			"%s: --url takes the %q layout only and the configured layout is %q: add --layout %s",
			location, exportlayout.Flat, layout, exportlayout.Flat,
		)
	}

	return openedStore{
		inner:    httpdriver.New(u, nil),
		location: location,
		readOnly: true,
		close:    func() error { return nil },
	}, nil
}

// redactUrl keeps the scheme, the host and the path. The user info and the
// query may hold credentials or signatures, as in httpdriver.
func redactUrl(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
}
