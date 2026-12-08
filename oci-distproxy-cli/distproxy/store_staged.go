package distproxy

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// StagedStoreDir returns the directory of the staged store:
// <user cache dir>/oci-distproxy/store. userCacheDir returns the user cache
// directory. A nil userCacheDir is os.UserCacheDir.
//
// podman push, podman pull and store hold use the staged store when no
// store is configured. It is a store directory in the registry layout.
func StagedStoreDir(userCacheDir func() (string, error)) (string, error) {
	if userCacheDir == nil {
		userCacheDir = os.UserCacheDir
	}

	base, err := userCacheDir()
	if err != nil {
		return "", fmt.Errorf("staged store: %w", err)
	}

	return filepath.Join(base, stagedStorePath), nil
}

// stagedStorePath is the place of the staged store below the user cache
// directory.
const stagedStorePath = "oci-distproxy/store"

// withStagedStore returns c with the staged store as its store directory
// when c sets no store location. A c with a location is returned as it is.
//
// The other store options stay, so validate still refuses an option of
// another store kind, such as --url-write without --url.
//
// The merged config does not tell a layout given by the user from the
// default. A layout other than registry is refused, because the staged
// store holds the registry layout and an export driver of another layout
// would refuse it or write a second layout beside it.
func (c StoreConfig) withStagedStore(userCacheDir func() (string, error)) (StoreConfig, error) {
	if c.Dir != "" || c.Tar != "" || c.Url != "" || c.S3.Bucket != "" {
		return c, nil
	}

	dir, err := StagedStoreDir(userCacheDir)
	if err != nil {
		return StoreConfig{}, err
	}

	if c.Layout != "" && c.Layout != string(exportlayout.Registry) {
		return StoreConfig{}, fmt.Errorf(
			"the staged store %q has the layout %q and the configured layout is %q: "+
				"name a store with --dir to use the layout %q",
			dir, exportlayout.Registry, c.Layout, c.Layout,
		)
	}

	c.Dir = dir
	c.Layout = string(exportlayout.Registry)

	return c, nil
}
