package distproxy

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/stageddriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// openUrlStore opens a flat store on a plain HTTP file server. Only the flat
// layout works, because it finds every file by a known name and a plain file
// server lists no directories.
//
// Without write the store is read-only. With write the driver stores pushed
// files with PUT, and the uploads in progress stay in the stage directory
// stageDir until each file is complete. The flat layout writes every file
// except refset.json piece by piece, and a plain file server cannot append.
// See openStageDir for the directory rules. Error messages name the store
// flags with the prefix flags.
func openUrlStore(
	raw string,
	layout exportlayout.Layout,
	write bool,
	stageDir string,
	flags storeFlags,
) (openedStore, error) {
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
			"%s: %s takes the %q layout only and the configured layout is %q: add %s %s",
			location, flags.flag("url"), exportlayout.Flat, layout,
			flags.flag("layout"), exportlayout.Flat,
		)
	}

	if !write {
		return openedStore{
			inner:    httpdriver.New(u, nil),
			location: location,
			readOnly: true,
			close:    func(bool) error { return nil },
		}, nil
	}

	stage, err := openStageDir(stageDir)
	if err != nil {
		return openedStore{}, fmt.Errorf("%s: %w", location, err)
	}

	return openedStore{
		inner:    stageddriver.New(stage.driver, httpdriver.New(u, nil, httpdriver.WithWrite())),
		location: location,
		close:    func(bool) error { return stage.close() },
	}, nil
}

// redactUrl keeps the scheme, the host and the path. The user info and the
// query may hold credentials or signatures, as in httpdriver.
func redactUrl(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
}
