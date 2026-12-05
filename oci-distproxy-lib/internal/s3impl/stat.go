package s3impl

import (
	"context"
	"errors"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

// exactStat corrects Stat of the s3-aws driver and delegates every other
// method unchanged.
//
// s3-aws answers a Stat that misses an object with a listing of the path as
// a bare key prefix. Any key that merely starts with the path then makes the
// path a directory: "/refs" when only "/refset.json" exists, or
// "/sha256_ccc" when only a temporary "/sha256_ccc.<suffix>.tmp" exists.
// exactStat confirms each directory answer with List of the exact path,
// whose listing ends the prefix with a slash.
//
// Walk of s3-aws lists with the path plus a slash and infers directories
// from the keys it lists, so it is exact already and never calls Stat.
type exactStat struct {
	storagedriver.StorageDriver
}

func (d exactStat) Stat(ctx context.Context, path string) (storagedriver.FileInfo, error) {
	fi, err := d.StorageDriver.Stat(ctx, path)

	if path == "/" {
		return d.statRoot(fi, err)
	}

	if err != nil || !fi.IsDir() {
		return fi, err
	}

	// List reads every page of the directory: one request per thousand
	// direct children. A listing of at most one key would do, but it needs
	// the S3 client, which s3-aws does not expose.
	if _, err := d.List(ctx, path); err != nil {
		if isNotFound(err) {
			return nil, storagedriver.PathNotFoundError{Path: path, DriverName: d.Name()}
		}

		return nil, err
	}

	return fi, nil
}

// statRoot reports the root as a directory whenever the bucket answered.
//
// The root of an empty bucket or prefix is the root of an empty store, as
// the root directory of an empty directory store is. The listing behind the
// root answer already ends with a slash, or covers the whole bucket, so it
// needs no confirmation.
func (d exactStat) statRoot(
	fi storagedriver.FileInfo,
	err error,
) (storagedriver.FileInfo, error) {
	if err != nil && !isNotFound(err) {
		return nil, err
	}

	if fi != nil && fi.IsDir() {
		return fi, nil
	}

	return storagedriver.FileInfoInternal{
		FileInfoFields: storagedriver.FileInfoFields{Path: "/", IsDir: true},
	}, nil
}

func isNotFound(err error) bool {
	_, ok := errors.AsType[storagedriver.PathNotFoundError](err)
	return ok
}
