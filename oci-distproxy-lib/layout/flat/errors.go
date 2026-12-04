package flat

import (
	"errors"
	"fmt"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// errMissing aborts an update whose target does not exist.
var errMissing = errors.New("missing")

// updateError translates the error of an update for the registry path p.
func (d *driver) updateError(p rp.Path, op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errMissing):
		return d.base.NotFound(p)
	default:
		return fmt.Errorf("flat: %s: %w", op, err)
	}
}

func unsupported(op, p string) error {
	return fmt.Errorf("flat: %s %q: the flat layout has no such path", op, p)
}
