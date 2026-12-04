// Package exportlayout names the layouts a store can hold and builds the
// storage driver the registry stores through for each.
package exportlayout

import (
	"context"
	"fmt"
	"log/slog"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/flat"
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
//
// The flat layout reads its store when it is built, so New may fail on the
// content of the store and takes ctx for that read. The warnings report
// what the store holds that this version does not know, such as unknown
// keys of refset.json. The server starts despite them.
//
// The export drivers log a warning when they store a blob a second time
// under another digest. The registry layout ignores opts.
func New(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	layout Layout,
	opts ...Option,
) (driver storagedriver.StorageDriver, warnings []error, err error) {
	switch layout {
	case Registry:
		return inner, nil, nil
	case ModifiedOci:
		return modoci.New(inner, opts...), nil, nil
	case Flat:
		d, warnings, err := flat.New(ctx, inner, opts...)
		if err != nil {
			return nil, nil, fmt.Errorf("exportlayout: layout %q: %w", layout, err)
		}

		return d, warnings, nil
	default:
		return nil, nil, fmt.Errorf(
			"exportlayout: unknown layout %q, want %q, %q or %q",
			layout, Registry, ModifiedOci, Flat,
		)
	}
}

// Option configures the driver of an export layout.
type Option = exportdriver.Option

// WithLogger sets the logger of the warnings of the export drivers. Nil
// discards them.
func WithLogger(l *slog.Logger) Option {
	return exportdriver.WithLogger(l)
}
