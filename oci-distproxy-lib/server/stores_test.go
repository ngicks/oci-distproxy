package server_test

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/fileservertest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
)

// testStore is where the store of a test lives: a directory, a directory
// behind a file server, or a prefix in a bucket.
type testStore interface {
	// inner returns a new driver on the store, as a new run of the command
	// opens it.
	inner(t *testing.T) storagedriver.StorageDriver
	// files returns the content of every file of the store by
	// slash-separated path, without the uploads in progress.
	files(t *testing.T) map[string][]byte
	// writes runs fn and returns the sorted paths of the store files that fn
	// added, replaced or removed, without the uploads in progress.
	writes(t *testing.T, fn func()) []string
}

// storeKind names a way to create a fresh empty testStore.
type storeKind struct {
	name     string
	newStore func(t *testing.T) testStore
}

var (
	dirKind = storeKind{name: "dir", newStore: newDirStore}
	// s3Kind skips in short mode and when versitygw cannot start. The skip
	// reaches only the rows of this kind, because the service starts inside
	// them.
	s3Kind = storeKind{name: "s3", newStore: newS3Store}
)

// registryKinds are the stores the tests of the registry layout run on.
var registryKinds = []storeKind{dirKind, s3Kind}

// forEachKind runs test on a fresh store of each kind.
func forEachKind(t *testing.T, kinds []storeKind, test func(t *testing.T, st testStore)) {
	t.Helper()

	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) { test(t, k.newStore(t)) })
	}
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

func assertNoWrites(t *testing.T, st testStore, fn func()) {
	t.Helper()

	if got := st.writes(t, fn); len(got) > 0 {
		t.Errorf("store files written: %v, want none", got)
	}
}

// dirStore is a store in a directory, read through the file system.
type dirStore struct {
	dir string
}

func newDirStore(t *testing.T) testStore {
	return dirStore{dir: t.TempDir()}
}

func (s dirStore) inner(t *testing.T) storagedriver.StorageDriver {
	t.Helper()

	return newDriver(t, s.dir)
}

func (s dirStore) files(t *testing.T) map[string][]byte {
	t.Helper()

	return storeFiles(t, s.dir)
}

func (s dirStore) writes(t *testing.T, fn func()) []string {
	t.Helper()

	return dirWrites(t, s.dir, fn)
}

// fileServerStore is a flat store on a file server over a directory. Each
// inner driver stages its uploads on a new empty directory, the way each
// run of the command does.
type fileServerStore struct {
	dir    string
	server *fileservertest.Server
}

func newFileServerStore(t *testing.T) testStore {
	t.Helper()

	dir := t.TempDir()

	return fileServerStore{dir: dir, server: fileservertest.Start(t, dir)}
}

func (s fileServerStore) inner(t *testing.T) storagedriver.StorageDriver {
	t.Helper()

	inner, _ := stagedOn(t, s.server)

	return inner
}

func (s fileServerStore) files(t *testing.T) map[string][]byte {
	t.Helper()

	return storeFiles(t, s.dir)
}

func (s fileServerStore) writes(t *testing.T, fn func()) []string {
	t.Helper()

	return dirWrites(t, s.dir, fn)
}

// dirWrites compares the files of dir before and after fn by identity,
// modification time and content. It backdates every file first, so a
// rewrite shows up whatever the clock granularity of the file system is.
func dirWrites(t *testing.T, dir string, fn func()) []string {
	t.Helper()

	backdate(t, dir)
	before := snapshot(t, dir)

	fn()

	after := snapshot(t, dir)

	var out []string

	for p, b := range before {
		a, ok := after[p]
		if !ok || !os.SameFile(b.info, a.info) || !a.info.ModTime().Equal(b.info.ModTime()) ||
			!bytes.Equal(a.content, b.content) {
			out = append(out, p)
		}
	}

	for p := range after {
		if _, ok := before[p]; !ok {
			out = append(out, p)
		}
	}

	slices.Sort(out)

	return out
}
