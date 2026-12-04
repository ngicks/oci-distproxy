package exportlayout

import (
	"context"
	"fmt"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
)

// Detect reports the layout the store holds. An empty store reports ok false.
//
// Each layout is recognized by a marker path at the store root:
// docker/registry/v2 for Registry, refset.json for Flat and refs or blobs
// for ModifiedOci. Upload leftovers under .uploads mark no layout, because
// both export layouts keep uploads there and an interrupted first push
// leaves nothing else. A store that holds the markers of two layouts is an
// error naming both.
//
// Detect only stats the marker paths, so it works on an inner driver that
// cannot list, such as a plain HTTP file server. A marker counts whatever
// kind of entry it is, because such a server may report a directory as a
// file.
func Detect(
	ctx context.Context,
	inner storagedriver.StorageDriver,
) (layout Layout, ok bool, err error) {
	var found []Layout

	for _, m := range markers {
		hit, err := anyExists(ctx, inner, m.paths)
		if err != nil {
			return "", false, fmt.Errorf("exportlayout: detect layout: %w", err)
		}

		if hit {
			found = append(found, m.layout)
		}
	}

	switch len(found) {
	case 0:
		return "", false, nil
	case 1:
		return found[0], true, nil
	default:
		names := make([]string, len(found))
		for i, l := range found {
			names[i] = fmt.Sprintf("%q", l)
		}

		return "", false, fmt.Errorf(
			"exportlayout: detect layout: the store holds the markers of the layouts %s",
			strings.Join(names, " and "),
		)
	}
}

type marker struct {
	layout Layout
	paths  []string
}

var markers = []marker{
	{layout: Registry, paths: []string{"/docker/registry/v2"}},
	{layout: ModifiedOci, paths: []string{"/refs", "/blobs"}},
	{layout: Flat, paths: []string{"/refset.json"}},
}

func anyExists(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	paths []string,
) (bool, error) {
	for _, p := range paths {
		_, err := inner.Stat(ctx, p)

		switch {
		case err == nil:
			return true, nil
		case exportdriver.IsNotFound(err):
		default:
			return false, fmt.Errorf("stat %s: %w", p, err)
		}
	}

	return false, nil
}
