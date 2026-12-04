package prune

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// entry is one child of a listed directory.
type entry struct {
	path  string
	name  string
	isDir bool
	size  int64
}

// poolBlob is a pool file whose name is a digest.
type poolBlob struct {
	item   Item
	digest digest.Digest
}

// list returns the children of dir with their kind and size. A missing dir
// has no children.
//
// The driver refuses a path outside its alphabet. No name the layouts write
// falls outside it, so such an entry is neither listed nor read.
func list(ctx context.Context, inner storagedriver.StorageDriver, dir string) ([]entry, error) {
	return listEntries(ctx, inner, dir, false)
}

// listRefArea is list for a directory that holds refs. It fails on an entry
// outside the alphabet of the driver. Such an entry may still be a ref that
// skopeo reads, and leaving it out would take its blobs as floating.
func listRefArea(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	dir string,
) ([]entry, error) {
	return listEntries(ctx, inner, dir, true)
}

func listEntries(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	dir string,
	refuseForeign bool,
) ([]entry, error) {
	paths, err := inner.List(ctx, dir)

	switch {
	case err == nil:
	case exportdriver.IsNotFound(err):
		return nil, nil
	default:
		if _, ok := errors.AsType[storagedriver.ErrUnsupportedMethod](err); ok {
			return nil, fmt.Errorf("prune: list %s: %w: %w", dir, errNeedsDirectory, err)
		}

		return nil, fmt.Errorf("prune: list %s: %w", dir, err)
	}

	out := make([]entry, 0, len(paths))

	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		if !storagedriver.PathRegexp.MatchString(p) {
			if refuseForeign {
				return nil, fmt.Errorf(
					"prune: %q in the refs of the store has a name the layout never writes", p,
				)
			}

			continue
		}

		fi, err := inner.Stat(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("prune: stat %s: %w", p, err)
		}

		out = append(out, entry{path: p, name: path.Base(p), isDir: fi.IsDir(), size: fi.Size()})
	}

	return out, nil
}

// exists reports whether p is present in the store.
func exists(ctx context.Context, inner storagedriver.StorageDriver, p string) (bool, error) {
	_, err := inner.Stat(ctx, p)

	switch {
	case err == nil:
		return true, nil
	case exportdriver.IsNotFound(err):
		return false, nil
	default:
		return false, fmt.Errorf("prune: stat %s: %w", p, err)
	}
}

// refuseMarkers fails when any of paths exists. Each marks a layout other
// than the one prune was told, and reading the store as the wrong layout
// would take every blob as floating.
func refuseMarkers(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	layout exportlayout.Layout,
	paths ...string,
) error {
	for _, p := range paths {
		ok, err := exists(ctx, inner, p)
		if err != nil {
			return err
		}

		if ok {
			return fmt.Errorf("prune: store holds %s, which layout %s does not have", p, layout)
		}
	}

	return nil
}

// registryRoot marks a store of the registry layout.
const registryRoot = "/docker/registry/v2"

// scanUploads lists the files below the uploads directory that an upload
// writes. Other files are left alone. The inner driver follows symbolic
// links, so a link below .uploads would otherwise list the pool or the refs
// it points at as uploads.
func (s *scan) scanUploads(ctx context.Context) error {
	return s.walkFiles(ctx, exportdriver.UploadsDir, func(e entry) {
		if isUploadFile(e.path) {
			s.uploads = append(s.uploads, Item{Path: e.path, Size: e.size})
		}
	})
}

// isUploadFile reports whether p names a file the registry writes in an
// upload directory: data, startedat, hashstates/<alg>/<offset>, or a
// temporary file of an atomic write of one of them.
func isUploadFile(p string) bool {
	rest, ok := strings.CutPrefix(p, exportdriver.UploadsDir+"/")
	if !ok {
		return false
	}

	if target, ok := tempTarget(path.Base(rest)); ok {
		rest = path.Join(path.Dir(rest), target)
	}

	return uploadFileRegexp.MatchString(rest)
}

// uploadFileRegexp matches <name>/<id>/<file> below .uploads. The name has
// at least one segment.
var uploadFileRegexp = regexp.MustCompile(
	`^(?:[^/]+/)+[^/]+/(?:data|startedat|hashstates/[a-z0-9]+/[0-9]+)$`,
)

func (s *scan) walkFiles(ctx context.Context, dir string, f func(entry)) error {
	entries, err := list(ctx, s.inner, dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if !e.isDir {
			f(e)
			continue
		}

		if err := s.walkFiles(ctx, e.path, f); err != nil {
			return err
		}
	}

	return nil
}

// addTemporary lists e when it is a file that the atomic write of the
// inner driver left for a file named target, and target is accepted by
// isTarget.
func (s *scan) addTemporary(e entry, isTarget func(target string) bool) bool {
	target, ok := tempTarget(e.name)
	if e.isDir || !ok || !isTarget(target) {
		return false
	}

	s.temporary = append(s.temporary, Item{Path: e.path, Size: e.size})

	return true
}

// tempTarget returns the name of the file a temporary file of
// vrootdriver.PutContent was written for. PutContent names it
// <target>.<crypto/rand.Text()>.tmp, and Text gives 26 characters of the
// base32 alphabet of RFC 4648.
func tempTarget(name string) (string, bool) {
	m := tempRegexp.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}

	return m[1], true
}

var tempRegexp = regexp.MustCompile(`^(.+)\.[A-Z2-7]{26}\.tmp$`)

// parseFlatBlob parses a flat pool name <alg>_<hex>.
func parseFlatBlob(name string) (digest.Digest, bool) {
	alg, hex, ok := strings.Cut(name, "_")
	if !ok {
		return "", false
	}

	return parseBlob(alg, hex)
}

// parseBlob accepts the digests of available algorithms only, which is what
// the registry stores.
func parseBlob(alg, hex string) (digest.Digest, bool) {
	dgst := digest.NewDigestFromEncoded(digest.Algorithm(alg), hex)
	return dgst, dgst.Validate() == nil
}
