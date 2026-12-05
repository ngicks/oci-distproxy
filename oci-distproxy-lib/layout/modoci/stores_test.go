package modoci_test

import (
	"errors"
	"fmt"
	"os"
	"path"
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

	return store{open: func(t *testing.T) storagedriver.StorageDriver {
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
	bucket := svc.NewBucket(t)

	return store{open: func(t *testing.T) storagedriver.StorageDriver {
		t.Helper()

		return svc.Driver(t, bucket, "stores/a")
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

func removeFile(t *testing.T, st store, rel string) {
	t.Helper()

	if err := st.open(t).Delete(t.Context(), "/"+rel); err != nil {
		t.Fatalf("remove %s: %v", rel, err)
	}
}

// exists reports whether a file or a directory with a file below it is at
// rel.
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

// storeEntries returns the names at the root of the store. A bucket has no
// empty root to list, so a missing root reads as empty.
func storeEntries(t *testing.T, st store) []string {
	t.Helper()

	entries, err := st.open(t).List(t.Context(), "/")
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
		return nil
	}

	if err != nil {
		t.Fatalf("list the store: %v", err)
	}

	for i, e := range entries {
		entries[i] = path.Base(e)
	}

	return entries
}
