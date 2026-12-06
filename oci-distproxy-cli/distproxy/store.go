package distproxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

var errNoStore = errors.New(
	"no store: set --dir, store.dir in the config file, or " + EnvPrefix + "STORE_DIR, " +
		"or serve a store with --tar, --url or --s3-bucket",
)

// layouts lists the values of store.layout in the order error messages name
// them.
var layouts = []exportlayout.Layout{
	exportlayout.Registry,
	exportlayout.ModifiedOci,
	exportlayout.Flat,
}

// openedStore is the inner driver of a store before the export driver of its
// layout wraps it.
type openedStore struct {
	inner  storagedriver.StorageDriver
	layout exportlayout.Layout
	// location names the store in error messages. It never holds url user
	// info.
	location string
	// readOnly reports a store that cannot take writes whatever the config
	// says.
	readOnly bool
	close    func() error
}

// openStore opens the store cfg locates. A store opened with readOnly is not
// changed on disk, and neither a directory store nor a stage directory is
// then created. The caller calls close of the result when done.
func openStore(ctx context.Context, cfg StoreConfig, readOnly bool) (openedStore, error) {
	layout, err := cfg.validate()
	if err != nil {
		return openedStore{}, err
	}

	var s openedStore

	switch {
	case cfg.Dir != "":
		s, err = openDirStore(cfg.Dir, !readOnly, readOnly)
	case cfg.Tar != "":
		s, err = openTarStore(cfg.Tar, layout)
	case cfg.Url != "":
		s, err = openUrlStore(cfg.Url, layout, cfg.UrlWrite && !readOnly, cfg.StageDir)
	case cfg.S3.Bucket != "":
		s, err = openS3Store(ctx, cfg.S3)
	}

	if err != nil {
		return openedStore{}, err
	}

	s.layout = layout

	return s, nil
}

// exportDriver wraps the inner driver with the export driver of the
// configured layout. It refuses a store that holds another layout, because
// the export driver would read nothing of it and write a second layout
// beside it. The warnings report content of the store the export driver
// does not know. opts configure the export driver.
func (s openedStore) exportDriver(
	ctx context.Context,
	opts ...exportlayout.Option,
) (storagedriver.StorageDriver, []error, error) {
	detected, ok, err := exportlayout.Detect(ctx, s.inner)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.location, err)
	}

	if ok && detected != s.layout {
		return nil, nil, s.layoutMismatch(detected)
	}

	d, warnings, err := exportlayout.New(ctx, s.inner, s.layout, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.location, err)
	}

	return d, warnings, nil
}

// layoutMismatch is the error about a store that holds the layout detected
// instead of the configured one.
func (s openedStore) layoutMismatch(detected exportlayout.Layout) error {
	return fmt.Errorf(
		"%s holds the layout %q and the configured layout is %q: set --layout %s",
		s.location, detected, s.layout, detected,
	)
}

// validate checks that exactly one location is set and that the layout is
// known, and returns the layout.
func (c StoreConfig) validate() (exportlayout.Layout, error) {
	if err := c.validateUrlWrite(); err != nil {
		return "", err
	}

	if err := c.S3.validate(); err != nil {
		return "", err
	}

	var set []string

	for _, l := range []struct{ name, value string }{
		{"dir", c.Dir}, {"tar", c.Tar}, {"url", c.Url}, {"s3-bucket", c.S3.Bucket},
	} {
		if l.value != "" {
			set = append(set, "--"+l.name)
		}
	}

	switch len(set) {
	case 0:
		return "", errNoStore
	case 1:
	default:
		return "", fmt.Errorf(
			"%s are set: set only one of --dir, --tar, --url and --s3-bucket",
			strings.Join(set, " and "),
		)
	}

	layout := exportlayout.Layout(c.Layout)
	if !slices.Contains(layouts, layout) {
		return "", fmt.Errorf(
			"unknown store layout %q: want %q, %q or %q",
			c.Layout, layouts[0], layouts[1], layouts[2],
		)
	}

	return layout, nil
}

// checkWritable refuses a store that takes no writes whatever the config
// says: a tar store, and a url store without url write. urlWriteFlag names
// the flag that turns url write on.
func (c StoreConfig) checkWritable(urlWriteFlag string) error {
	switch {
	case c.Tar != "":
		return fmt.Errorf("tar store %q is read-only", c.Tar)
	case c.Url != "" && !c.UrlWrite:
		return fmt.Errorf("a url store without %s is read-only", urlWriteFlag)
	}

	return nil
}

// validateUrlWrite refuses the options of a written url store on any other
// store. An option that does nothing would hide a mistake in the config.
func (c StoreConfig) validateUrlWrite() error {
	switch {
	case c.UrlWrite && c.Url == "":
		return errors.New(
			"--url-write is set without --url: --url-write writes to the file server of --url",
		)
	case c.StageDir != "" && !c.UrlWrite:
		return errors.New(
			"--stage-dir is set without --url-write: the stage directory serves --url-write only",
		)
	}

	return nil
}

// openDirStore opens the store directory dir. With create it creates a
// missing directory, and without it a missing directory is an error. With
// readOnly every write through the store fails.
func openDirStore(dir string, create, readOnly bool) (openedStore, error) {
	location := fmt.Sprintf("store directory %q", dir)

	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return openedStore{}, fmt.Errorf("create %s: %w", location, err)
		}
	}

	osFsys, err := osfs.NewFs(dir)
	if err != nil {
		return openedStore{}, fmt.Errorf("open %s: %w", location, err)
	}

	fsys := vroot.Widen(osFsys)
	if readOnly {
		// The registry rejects writes over HTTP by itself. The wrapper also
		// stops any write the registry or the export driver would make on its
		// own.
		fsys = vroot.Widen(vroot.NewReadOnlyFs(fsys))
	}

	return openedStore{
		inner:    vrootdriver.New(fsys),
		location: location,
		close:    func() error { return nil },
	}, nil
}
