package exportdriver

import (
	"errors"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

func DirInfo(p string, modTime time.Time) storagedriver.FileInfo {
	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path:    p,
		ModTime: modTime,
		IsDir:   true,
	}}
}

// LinkInfo describes a link file of the registry at p whose content the
// layout synthesizes. asDir describes the directory of the link instead.
func LinkInfo(p string, asDir bool, content []byte, modTime time.Time) storagedriver.FileInfo {
	if asDir {
		return DirInfo(p, modTime)
	}

	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path:    p,
		Size:    int64(len(content)),
		ModTime: modTime,
	}}
}

func IsNotFound(err error) bool {
	_, ok := errors.AsType[storagedriver.PathNotFoundError](err)
	return ok
}
