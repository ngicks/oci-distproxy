package prune

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
)

// ErrRefused is wrapped by the error of Apply when it refuses the plan
// before removing anything. Nothing was removed then.
var ErrRefused = errors.New("prune: plan refused")

// Apply removes every file of plan from the store on inner, the driver
// NewPlan scanned. No server may run on the store.
//
// Apply checks every item before it removes any. An item outside the area
// its slice covers fails the whole plan: Blobs takes pool blob names,
// Uploads takes the files of uploads below .uploads, and Temporary takes
// temporary files of atomic writes and the oci-layout of a modified-oci ref
// without index.json.
//
// A refused plan leaves the store as it is, and the error wraps ErrRefused.
//
// Apply then removes the items, an item already gone included. A failed
// removal does not stop the others, because each item stands alone and a
// later NewPlan lists what is left. The returned error joins one error per
// failed path. Apply finally removes the directory of each removed
// oci-layout, every directory below .uploads that holds no file, and
// .uploads itself when it ends up empty. It sweeps .uploads even for a plan
// without uploads, because a finished upload leaves its empty directories
// behind and the export drivers cannot remove them safely while serving.
func Apply(ctx context.Context, inner storagedriver.StorageDriver, plan Plan) error {
	for _, c := range []struct {
		name  string
		items []Item
		check func(context.Context, storagedriver.StorageDriver, string) error
	}{
		{"blob", plan.Blobs, checkBlob},
		{"upload", plan.Uploads, checkUpload},
		{"temporary file", plan.Temporary, checkTemporary},
	} {
		for _, item := range c.items {
			if err := c.check(ctx, inner, item.Path); err != nil {
				return fmt.Errorf("%w: %s %q: %w", ErrRefused, c.name, item.Path, err)
			}
		}
	}

	var errs []error

	for _, item := range slices.Concat(plan.Blobs, plan.Uploads, plan.Temporary) {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}

		if err := remove(ctx, inner, item.Path); err != nil {
			errs = append(errs, err)
		}
	}

	for _, item := range plan.Temporary {
		if path.Base(item.Path) != ocispec.ImageLayoutFile {
			continue
		}

		if err := removeEmptyDir(ctx, inner, path.Dir(item.Path)); err != nil {
			errs = append(errs, err)
		}
	}

	if err := removeEmptyTree(ctx, inner, exportdriver.UploadsDir); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

func checkBlob(ctx context.Context, inner storagedriver.StorageDriver, p string) error {
	if !isBlobPath(p) {
		return errors.New("not a pool blob path")
	}

	return checkFile(ctx, inner, p)
}

func checkUpload(ctx context.Context, inner storagedriver.StorageDriver, p string) error {
	if !isClean(p) || !strings.HasPrefix(p, exportdriver.UploadsDir+"/") {
		return fmt.Errorf("not below %s", exportdriver.UploadsDir)
	}

	if !isUploadFile(p) {
		return errors.New("not a file an upload writes")
	}

	return checkFile(ctx, inner, p)
}

// checkTemporary takes the oci-layout of a ref only while the ref has no
// index.json, because removing it from a committed ref breaks the ref.
func checkTemporary(ctx context.Context, inner storagedriver.StorageDriver, p string) error {
	if !isClean(p) {
		return errors.New("not a clean absolute path")
	}

	if _, ok := exportdriver.TempTarget(path.Base(p)); ok {
		return checkFile(ctx, inner, p)
	}

	dir := path.Dir(p)
	if path.Base(p) != ocispec.ImageLayoutFile || !isModociRefDir(dir) {
		return errors.New("neither a temporary file nor the oci-layout of a ref")
	}

	committed, err := exists(ctx, inner, path.Join(dir, ocispec.ImageIndexFile))
	if err != nil {
		return err
	}

	if committed {
		return fmt.Errorf("the ref has %s", ocispec.ImageIndexFile)
	}

	return checkFile(ctx, inner, p)
}

// checkFile refuses a directory, because the Delete of a driver removes a
// directory with everything below it.
func checkFile(ctx context.Context, inner storagedriver.StorageDriver, p string) error {
	fi, err := inner.Stat(ctx, p)

	switch {
	case exportdriver.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("stat: %w", err)
	case fi.IsDir():
		return errors.New("a directory")
	default:
		return nil
	}
}

func isClean(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p
}

// isBlobPath accepts the pool names of both export layouts, because a plan
// does not carry its layout.
func isBlobPath(p string) bool {
	if !isClean(p) {
		return false
	}

	dir, name := path.Split(p)
	if dir == "/" {
		_, ok := parseFlatBlob(name)
		return ok
	}

	algDir, alg := path.Split(strings.TrimSuffix(dir, "/"))
	_, ok := parseBlob(alg, name)

	return ok && algDir == modociBlobsDir+"/"
}

// isModociRefDir accepts refs/<name>/_tag/<tag> and refs/<name>/_<alg>/<hex>.
func isModociRefDir(dir string) bool {
	rest, ok := strings.CutPrefix(dir, modociRefsDir+"/")
	if !ok {
		return false
	}

	segs := strings.Split(rest, "/")
	if len(segs) < 3 {
		return false
	}

	kind, last := segs[len(segs)-2], segs[len(segs)-1]
	if kind == modociTagDir {
		return true
	}

	alg, ok := strings.CutPrefix(kind, "_")
	_, valid := parseBlob(alg, last)

	return ok && valid
}

func remove(ctx context.Context, inner storagedriver.StorageDriver, p string) error {
	if err := inner.Delete(ctx, p); err != nil && !exportdriver.IsNotFound(err) {
		return fmt.Errorf("prune: delete %s: %w", p, err)
	}

	return nil
}

// removeEmptyDir removes dir when it has no entry. The check comes first
// because Delete removes a directory with everything below it.
func removeEmptyDir(ctx context.Context, inner storagedriver.StorageDriver, dir string) error {
	entries, err := inner.List(ctx, dir)

	switch {
	case exportdriver.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("prune: list %s: %w", dir, err)
	case len(entries) > 0:
		return nil
	}

	return remove(ctx, inner, dir)
}

// removeEmptyTree removes every directory below dir that holds no file,
// deepest first, and dir itself when it ends up empty.
func removeEmptyTree(ctx context.Context, inner storagedriver.StorageDriver, dir string) error {
	entries, err := list(ctx, inner, dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if !e.isDir {
			continue
		}

		if err := removeEmptyTree(ctx, inner, e.path); err != nil {
			return err
		}
	}

	return removeEmptyDir(ctx, inner, dir)
}
