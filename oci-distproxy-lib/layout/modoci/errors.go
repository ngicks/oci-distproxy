package modoci

import (
	"errors"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// notFound reports a missing registry path. The registry type-switches on
// storagedriver.PathNotFoundError without unwrapping, so it stays bare.
func (d *driver) notFound(p registrypath.Path) error {
	return storagedriver.PathNotFoundError{Path: p.String(), DriverName: driverName}
}

// wrap translates an error of the inner driver at layoutPath into one about
// the registry path p. The error types the registry type-switches on stay
// bare and name p.
func (d *driver) wrap(op string, p registrypath.Path, layoutPath string, err error) error {
	if isNotFound(err) {
		return d.notFound(p)
	}

	if e, ok := errors.AsType[storagedriver.InvalidOffsetError](err); ok {
		return storagedriver.InvalidOffsetError{
			Path:       p.String(),
			Offset:     e.Offset,
			DriverName: driverName,
		}
	}

	return fmt.Errorf("modoci: %s %s at %s: %w", op, p, layoutPath, err)
}

// wrapRef is wrap for an operation on a ref.
func (d *driver) wrapRef(
	op string,
	r ref,
	p registrypath.Path,
	layoutPath string,
	err error,
) error {
	if isNotFound(err) {
		return d.notFound(p)
	}

	return fmt.Errorf("modoci: %s ref %s at %s: %w", op, r, layoutPath, err)
}

func unsupported(op, p string) error {
	return fmt.Errorf("modoci: %s %q: the modified-oci layout has no such path", op, p)
}

func isNotFound(err error) bool {
	_, ok := errors.AsType[storagedriver.PathNotFoundError](err)
	return ok
}
