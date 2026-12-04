package modoci

import (
	"fmt"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// wrapRef is exportdriver.Base.Wrap for an operation on a ref.
func (d *driver) wrapRef(
	op string,
	r ref,
	p registrypath.Path,
	layoutPath string,
	err error,
) error {
	if exportdriver.IsNotFound(err) {
		return d.base.NotFound(p)
	}

	return fmt.Errorf("modoci: %s ref %s at %s: %w", op, r, layoutPath, err)
}

func unsupported(op, p string) error {
	return fmt.Errorf("modoci: %s %q: the modified-oci layout has no such path", op, p)
}
