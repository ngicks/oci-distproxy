//go:build conformance

package conformance_test

import (
	"fmt"
	"net/url"
	"os"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/stageddriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/fileservertest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// storeKinds lists where a store lives and which layouts run there. Every
// pair runs every category on its own fresh store.
var storeKinds = []storeKind{
	{name: "dir", layouts: allLayouts, open: openDir},
	// The s3 rows skip in short mode and when versitygw cannot start. The
	// skip reaches only these rows, because the service starts inside them.
	{name: "s3", layouts: allLayouts, open: openS3},
	// A file server answers GET, HEAD and PUT only, so it carries the flat
	// layout alone: the other layouts list directories and rename.
	{name: "http-write", layouts: []exportlayout.Layout{exportlayout.Flat}, open: openHttpWrite},
}

var allLayouts = []exportlayout.Layout{
	exportlayout.Registry,
	exportlayout.ModifiedOci,
	exportlayout.Flat,
}

// s3 is one versitygw for every s3 row. Starting one per row would cost
// seconds and memory for each of twelve rows. TestMain stops it.
var s3 s3test.Shared

func TestMain(m *testing.M) {
	code := m.Run()

	if err := s3.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)

		code = 1
	}

	os.Exit(code)
}

type storeKind struct {
	name    string
	layouts []exportlayout.Layout
	// open returns the inner driver of a new empty store that lives until
	// the test ends.
	open func(t *testing.T) storagedriver.StorageDriver
}

func openDir(t *testing.T) storagedriver.StorageDriver {
	t.Helper()

	return newVrootDriver(t, t.TempDir())
}

func openS3(t *testing.T) storagedriver.StorageDriver {
	t.Helper()

	svc := s3.Get(t)

	return svc.Driver(t, svc.NewBucket(t), "stores/conformance")
}

// openHttpWrite composes the flat store on a writable file server the way
// the command does: uploads stage on a local directory, and finished files
// go to the file server with one PUT each.
func openHttpWrite(t *testing.T) storagedriver.StorageDriver {
	t.Helper()

	files := fileservertest.Start(t, t.TempDir())

	u, err := url.Parse(files.Url + "/")
	if err != nil {
		t.Fatalf("parse file server url: %v", err)
	}

	return stageddriver.New(
		newVrootDriver(t, t.TempDir()),
		httpdriver.New(u, nil, httpdriver.WithWrite()),
	)
}

func newVrootDriver(t *testing.T, dir string) storagedriver.StorageDriver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}
