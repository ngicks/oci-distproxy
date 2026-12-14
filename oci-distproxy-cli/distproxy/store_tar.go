package distproxy

import (
	"errors"
	"fmt"
	"os"

	"github.com/ngicks/go-fsys-helper/tarfs"
	"github.com/ngicks/go-fsys-helper/vroot"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// openTarStore opens an export store packed in a tar file. The archive root
// is the store root. A tar file takes no writes, so the store is read-only.
// The store must hold the modified-oci or the flat layout. Error messages
// name the store flags with the prefix flags.
func openTarStore(name string, layout exportlayout.Layout, flags storeFlags) (openedStore, error) {
	location := fmt.Sprintf("store tar file %q", name)

	if layout == exportlayout.Registry {
		return openedStore{}, fmt.Errorf(
			"%s: %s takes the layout %q or %q: pass %s",
			location, flags.flag("tar"), exportlayout.ModifiedOci, exportlayout.Flat,
			flags.flag("layout"),
		)
	}

	f, err := os.Open(name)
	if err != nil {
		return openedStore{}, fmt.Errorf("open %s: %w", location, err)
	}

	// tarfs reads every header once here and later reads member content at
	// offsets of f, so f stays open while the store is served.
	fsys, err := tarfs.New(f, nil)
	if err != nil {
		return openedStore{}, errors.Join(
			fmt.Errorf("read %s: %w", location, err),
			f.Close(),
		)
	}

	return openedStore{
		inner:    vrootdriver.New(vroot.FromIoFs(fsys, name)),
		location: location,
		readOnly: true,
		close:    func(bool) error { return f.Close() },
	}, nil
}
