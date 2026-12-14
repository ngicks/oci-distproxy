package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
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
		"or serve a store with --tar, --url, --s3-bucket or --ssh",
)

// storeFlags is the prefix of the store flags that error messages name. The
// store of serve, prune and podman has the bare flags such as --dir, and a
// side of skopeo copy has prefixed ones such as --src-dir.
type storeFlags string

// flag returns the store flag name with the prefix, as --<prefix><name>.
func (p storeFlags) flag(name string) string {
	return "--" + string(p) + name
}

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
	// flags names the store flags in error messages.
	flags storeFlags
	// close releases the store. interrupted reports that the run ended by
	// an interrupt, which may have reached the programs of the store too.
	close func(interrupted bool) error
}

// openStore opens the store cfg locates. A store opened with readOnly is not
// changed on disk, and neither a directory store nor a stage directory is
// then created. Error messages name the store flags with the prefix flags.
// The caller calls close of the result when done. remote runs the ssh
// command of an --ssh store.
//
// A store directory stays locked until close, shared with readOnly and
// exclusive without it. The note about a wait for the lock goes to stderr,
// and the end of ctx ends the wait. See lockStoreDir. The far node holds the
// same lock for an --ssh store.
func openStore(
	ctx context.Context,
	cfg StoreConfig,
	remote sshRemote,
	readOnly bool,
	flags storeFlags,
	stderr io.Writer,
) (openedStore, error) {
	layout, err := cfg.validate(flags)
	if err != nil {
		return openedStore{}, err
	}

	var s openedStore

	switch {
	case cfg.Dir != "":
		s, err = openDirStore(ctx, cfg.Dir, !readOnly, readOnly, stderr)
	case cfg.Tar != "":
		s, err = openTarStore(cfg.Tar, layout, flags)
	case cfg.Url != "":
		s, err = openUrlStore(cfg.Url, layout, cfg.UrlWrite && !readOnly, cfg.StageDir, flags)
	case cfg.S3.Bucket != "":
		s, err = openS3Store(ctx, cfg.S3)
	case cfg.Ssh != "":
		s, err = openSshStore(ctx, cfg.Ssh, layout, remote, readOnly, flags, stderr)
	}

	if err != nil {
		return openedStore{}, err
	}

	s.layout = layout
	s.flags = flags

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
		"%s holds the layout %q and the configured layout is %q: set %s %s",
		s.location, detected, s.layout, s.flags.flag("layout"), detected,
	)
}

// validate checks that exactly one location is set and that the layout is
// known, and returns the layout. Error messages name the store flags with the
// prefix flags.
func (c StoreConfig) validate(flags storeFlags) (exportlayout.Layout, error) {
	if err := c.validateUrlWrite(flags); err != nil {
		return "", err
	}

	if err := c.S3.validate(flags); err != nil {
		return "", err
	}

	dir, tar, url, bucket, ssh := flags.flag("dir"), flags.flag("tar"), flags.flag("url"),
		flags.flag("s3-bucket"), flags.flag("ssh")

	var set []string

	for _, l := range []struct{ flag, value string }{
		{dir, c.Dir}, {tar, c.Tar}, {url, c.Url}, {bucket, c.S3.Bucket}, {ssh, c.Ssh},
	} {
		if l.value != "" {
			set = append(set, l.flag)
		}
	}

	switch {
	case len(set) == 0 && flags == "":
		return "", errNoStore
	case len(set) == 0:
		return "", fmt.Errorf("no store: set %s, %s, %s, %s or %s", dir, tar, url, bucket, ssh)
	case len(set) > 1:
		return "", fmt.Errorf(
			"%s are set: set only one of %s, %s, %s, %s and %s",
			strings.Join(set, " and "), dir, tar, url, bucket, ssh,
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
// says: a tar store, and a url store without url write. The refusal of a tar
// store ends with need, which says why the store must take writes. The
// refusal of a url store names the url write flag with the prefix flags and
// tells to set it to action.
func (c StoreConfig) checkWritable(flags storeFlags, need, action string) error {
	switch {
	case c.Tar != "":
		return fmt.Errorf("tar store %q is read-only: %s", c.Tar, need)
	case c.Url != "" && !c.UrlWrite:
		urlWrite := flags.flag("url-write")

		return fmt.Errorf(
			"a url store without %s is read-only: set %s to %s", urlWrite, urlWrite, action,
		)
	}

	return nil
}

// validateUrlWrite refuses the options of a written url store on any other
// store. An option that does nothing would hide a mistake in the config.
func (c StoreConfig) validateUrlWrite(flags storeFlags) error {
	url, urlWrite, stageDir := flags.flag("url"), flags.flag("url-write"), flags.flag("stage-dir")

	switch {
	case c.UrlWrite && c.Url == "":
		return fmt.Errorf(
			"%s is set without %s: %s writes to the file server of %s",
			urlWrite, url, urlWrite, url,
		)
	case c.StageDir != "" && !c.UrlWrite:
		return fmt.Errorf(
			"%s is set without %s: the stage directory serves %s only",
			stageDir, urlWrite, urlWrite,
		)
	}

	return nil
}

// openDirStore opens the store directory dir. With create it creates a
// missing directory, and without it a missing directory is an error. With
// readOnly every write through the store fails.
//
// The store holds the lock of lockStoreDir on dir until close: a shared lock
// with readOnly and an exclusive lock without it. ctx and stderr serve the
// wait for the lock.
func openDirStore(
	ctx context.Context,
	dir string,
	create, readOnly bool,
	stderr io.Writer,
) (openedStore, error) {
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

	// The lock comes after the open, so a missing directory of a read-only
	// store fails with the error of the open.
	release, err := lockStoreDir(ctx, dir, !readOnly, stderr)
	if err != nil {
		return openedStore{}, err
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
		close:    func(bool) error { return release() },
	}, nil
}
