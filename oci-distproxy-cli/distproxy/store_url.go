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

	location := fmt.Sprintf("store url %q", withoutUserinfo(u))

	if u.Scheme != "http" && u.Scheme != "https" {
		return openedStore{}, fmt.Errorf(
			"%s: unsupported scheme %q: want http or https",
			location, u.Scheme,
		)
	}

	if u.Host == "" {
		return openedStore{}, fmt.Errorf("%s: no host", location)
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

func withoutUserinfo(u *url.URL) string {
	c := *u
	c.User = nil

	return c.String()
}
