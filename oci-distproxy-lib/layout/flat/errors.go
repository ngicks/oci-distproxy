package flat

import (
	"errors"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// errMissing aborts an update whose target does not exist.
var errMissing = errors.New("missing")

// notFound reports a missing registry path. The registry type-switches on
// storagedriver.PathNotFoundError without unwrapping, so it stays bare.
func (d *driver) notFound(p rp.Path) error {
	return storagedriver.PathNotFoundError{Path: p.String(), DriverName: driverName}
}

// updateError translates the error of an update for the registry path p.
func (d *driver) updateError(p rp.Path, op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errMissing):
		return d.notFound(p)
	default:
		return fmt.Errorf("flat: %s: %w", op, err)
	}
}

// wrap translates an error of the inner driver at layoutPath into one about
// the registry path p. The error types the registry type-switches on stay
// bare and name p.
func (d *driver) wrap(op string, p rp.Path, layoutPath string, err error) error {
	if exportdriver.IsNotFound(err) {
		return d.notFound(p)
	}

	if e, ok := errors.AsType[storagedriver.InvalidOffsetError](err); ok {
		return storagedriver.InvalidOffsetError{
			Path:       p.String(),
			Offset:     e.Offset,
			DriverName: driverName,
		}
	}

	return fmt.Errorf("flat: %s %s at %s: %w", op, p, layoutPath, err)
}

func unsupported(op, p string) error {
	return fmt.Errorf("flat: %s %q: the flat layout has no such path", op, p)
}
