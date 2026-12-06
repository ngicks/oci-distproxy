package distproxy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenStageDirRemovesUploadsLinkNotTarget(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	target := filepath.Join(outside, "earlier", "data")
	stage := filepath.Join(t.TempDir(), "stage")

	plant(t, target)

	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(stage, ".uploads")); err != nil {
		t.Fatal(err)
	}

	s, err := openStageDir(stage)
	if err != nil {
		t.Fatalf("openStageDir: %v", err)
	}

	if err := s.close(); err != nil {
		t.Errorf("close: %v", err)
	}

	if _, err := os.Lstat(filepath.Join(stage, ".uploads")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".uploads link after open: %v, want it removed", err)
	}

	if _, err := os.Stat(target); err != nil {
		t.Errorf("file behind the .uploads link: %v, want it kept", err)
	}
}

func TestOpenStageDirPermissionsAndRemoval(t *testing.T) {
	tmp := isolateTempDir(t)
	given := filepath.Join(t.TempDir(), "a", "stage")

	for _, dir := range []string{"", given} {
		s, err := openStageDir(dir)
		if err != nil {
			t.Fatalf("openStageDir(%q): %v", dir, err)
		}

		fi, err := os.Stat(s.path)
		if err != nil {
			t.Fatal(err)
		}

		if perm := fi.Mode().Perm(); perm != 0o700 {
			t.Errorf("openStageDir(%q): mode %v, want 0700", dir, perm)
		}

		if err := s.close(); err != nil {
			t.Errorf("close of %q: %v", dir, err)
		}
	}

	if stages := stageDirsIn(t, tmp); len(stages) != 0 {
		t.Errorf("created stage directories after close: %v, want none", stages)
	}

	if _, err := os.Stat(given); err != nil {
		t.Errorf("given stage directory after close: %v, want it kept", err)
	}
}
