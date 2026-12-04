// Package exportlayout names the layouts a store can hold and builds the
// storage driver the registry stores through for each.
package exportlayout

import (
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/modoci"
)

// Layout names the layout of a store.
type Layout string

const (
	// Registry is the layout of the reference registry.
	Registry Layout = "registry"
	// ModifiedOci keeps each ref as an OCI image layout directory beside one
	// shared blob directory.
	ModifiedOci Layout = "modified-oci"
	// Flat keeps every ref in one file beside the blobs.
	Flat Layout = "flat"
)

// New wraps inner with the export driver of layout. Registry returns inner.
func New(inner storagedriver.StorageDriver, layout Layout) (storagedriver.StorageDriver, error) {
	switch layout {
	case Registry:
		return inner, nil
	case ModifiedOci:
		return modoci.New(inner), nil
	case Flat:
		return nil, fmt.Errorf("exportlayout: layout %q is not implemented yet", layout)
	default:
		return nil, fmt.Errorf(
			"exportlayout: unknown layout %q, want %q, %q or %q",
			layout, Registry, ModifiedOci, Flat,
		)
	}
}
