package distproxy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
)

// stageDirPattern names the directory openStageDir creates when no stage
// directory is configured.
const stageDirPattern = "oci-distproxy-stage-*"

// stageDir is the local directory that holds the uploads in progress of a
// store written to an http file server.
type stageDir struct {
	path   string
	driver *vrootdriver.Driver
	close  func() error
}

// openStageDir opens the stage directory dir.
//
// An empty dir selects a new private directory below os.TempDir, and close
// removes it with everything in it. A given dir is created when missing and
// is never removed, because it may be a directory the user keeps. The
// .uploads directory inside it is removed at open: an export layout cannot
// resume an upload after a restart, so whatever an earlier run left there is
// garbage. Two servers must therefore not share one stage directory.
func openStageDir(dir string) (stageDir, error) {
	var s stageDir

	if dir == "" {
		created, err := os.MkdirTemp("", stageDirPattern)
		if err != nil {
			return stageDir{}, fmt.Errorf("create stage directory: %w", err)
		}

		s = stageDir{path: created, close: func() error { return os.RemoveAll(created) }}
	} else {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return stageDir{}, fmt.Errorf("create stage directory %q: %w", dir, err)
		}

		if err := os.RemoveAll(filepath.Join(dir, ".uploads")); err != nil {
			return stageDir{}, fmt.Errorf(
				"remove uploads of an earlier run from stage directory %q: %w", dir, err,
			)
		}

		s = stageDir{path: dir, close: func() error { return nil }}
	}

	fsys, err := osfs.NewFs(s.path)
	if err != nil {
		return stageDir{}, errors.Join(
			fmt.Errorf("open stage directory %q: %w", s.path, err),
			s.close(),
		)
	}

	s.driver = vrootdriver.New(vroot.Widen(fsys))

	return s, nil
}
