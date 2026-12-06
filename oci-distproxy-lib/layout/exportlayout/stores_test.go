package exportlayout_test

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
)

// store is a fresh empty store in a directory or below a prefix in a
// bucket. Tests plant and inspect its files through the inner driver, so
// the same assertions hold on both.
type store struct {
	// open returns a new inner driver on the store.
	open func(t *testing.T) storagedriver.StorageDriver
	// dir is the directory of a store in a directory and empty for a bucket.
	dir string
}

type storeKind struct {
	name     string
	newStore func(t *testing.T) store
}

// storeKinds are the stores each test runs on. The s3 kind skips in short
// mode and when versitygw cannot start, and the skip reaches only its own
// subtests.
var storeKinds = []storeKind{
	{name: "dir", newStore: newDirStore},
	{name: "s3", newStore: newS3Store},
	{name: "s3-bucket-root", newStore: newS3RootStore},
}

// s3 is one versitygw for every test of the package. One per test would
// cost seconds and memory each. TestMain stops it.
var s3 s3test.Shared

func TestMain(m *testing.M) {
	code := m.Run()

	if err := s3.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)

		code = 1
	}

	os.Exit(code)
}

// forEachStore runs test on a fresh store of each kind.
func forEachStore(t *testing.T, test func(t *testing.T, st store)) {
	t.Helper()

	for _, k := range storeKinds {
		t.Run(k.name, func(t *testing.T) { test(t, k.newStore(t)) })
	}
}

func newDirStore(t *testing.T) store {
	dir := t.TempDir()

	return store{dir: dir, open: func(t *testing.T) storagedriver.StorageDriver {
		t.Helper()

		fsys, err := osfs.NewFs(dir)
		if err != nil {
			t.Fatalf("osfs.NewFs: %v", err)
		}

		return vrootdriver.New(vroot.Widen(fsys))
	}}
}

func newS3Store(t *testing.T) store {
	t.Helper()

	svc := s3.Get(t)

	return s3StoreAt(svc, svc.NewBucket(t), "stores/a")
}

func newS3RootStore(t *testing.T) store {
	t.Helper()

	svc := s3.Get(t)

	return s3StoreAt(svc, svc.NewBucket(t), "")
}

func s3StoreAt(svc *s3test.Service, bucket, prefix string) store {
	return store{open: func(t *testing.T) storagedriver.StorageDriver {
		t.Helper()

		return svc.Driver(t, bucket, prefix)
	}}
}

func assertFile(t *testing.T, st store, rel, want string) {
	t.Helper()

	got, err := st.open(t).GetContent(t.Context(), "/"+rel)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v, want %q", rel, got, err, want)
	}
}

func writeFile(t *testing.T, st store, rel, content string) {
	t.Helper()

	if err := st.open(t).PutContent(t.Context(), "/"+rel, []byte(content)); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// makeDir creates an empty directory at rel in a directory store. A bucket
// has no directory without a key below it, so in a bucket makeDir writes a
// file into the directory.
func makeDir(t *testing.T, st store, rel string) {
	t.Helper()

	if st.dir == "" {
		writeFile(t, st, rel+"/placeholder", "")
		return
	}

	if err := os.MkdirAll(filepath.Join(st.dir, filepath.FromSlash(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
}

func exists(t *testing.T, st store, rel string) bool {
	t.Helper()

	_, err := st.open(t).Stat(t.Context(), "/"+rel)
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
		return false
	}

	if err != nil {
		t.Fatalf("stat %s: %v", rel, err)
	}

	return true
}

// storeEntries returns the names in the directory rel of the store, "."
// for the root. A bucket has no empty directory to list, so a missing
// directory reads as empty.
func storeEntries(t *testing.T, st store, rel string) []string {
	t.Helper()

	entries, err := st.open(t).List(t.Context(), path.Join("/", rel))
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
		return nil
	}

	if err != nil {
		t.Fatalf("list %s: %v", rel, err)
	}

	for i, e := range entries {
		entries[i] = path.Base(e)
	}

	return entries
}
