package distproxy

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// StagedStoreDir returns the directory of the staged store: the absolute
// form of configured, or <user cache dir>/oci-distproxy/store when
// configured is empty. A relative configured resolves against the working
// directory. userCacheDir returns the user cache directory. A nil
// userCacheDir is os.UserCacheDir.
//
// podman push, podman pull and store hold use the staged store when no
// store is configured. It is a store directory in the registry layout.
func StagedStoreDir(configured string, userCacheDir func() (string, error)) (string, error) {
	if configured != "" {
		dir, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("staged store: %w", err)
		}

		return dir, nil
	}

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
// when c sets no store location, and reports whether it did. stagedDir and
// userCacheDir locate the staged store as for StagedStoreDir. A c with a
// location is returned as it is.
//
// The other store options stay, so validate still refuses an option of
// another store kind, such as --url-write without --url.
//
// The merged config does not tell a layout given by the user from the
// default. A layout other than registry is refused, because the staged
// store holds the registry layout and an export driver of another layout
// would refuse it or write a second layout beside it.
func (c StoreConfig) withStagedStore(
	stagedDir string,
	userCacheDir func() (string, error),
) (_ StoreConfig, staged bool, err error) {
	if c.Dir != "" || c.Tar != "" || c.Url != "" || c.S3.Bucket != "" || c.Ssh != "" {
		return c, false, nil
	}

	dir, err := StagedStoreDir(stagedDir, userCacheDir)
	if err != nil {
		return StoreConfig{}, false, err
	}

	if c.Layout != "" && c.Layout != string(exportlayout.Registry) {
		return StoreConfig{}, false, fmt.Errorf(
			"the staged store %q has the layout %q and the configured layout is %q: "+
				"name a store with --dir to use the layout %q",
			dir, exportlayout.Registry, c.Layout, c.Layout,
		)
	}

	c.Dir = dir
	c.Layout = string(exportlayout.Registry)

	return c, true, nil
}

// createStagedStore creates the staged store dir with the directories above
// it that are missing. They get the mode 0700, as the XDG base directory
// specification asks of the directories it creates, because the staged
// store belongs to its user only. A store directory given by the user gets
// the mode 0755 of openDirStore instead.
func createStagedStore(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create staged store %q: %w", dir, err)
	}

	return nil
}
