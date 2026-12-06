package prune_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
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
	// svc and bucket name the bucket of a store in a bucket. The store
	// lies below s3Prefix.
	svc    *s3test.Service
	bucket string
}

const s3Prefix = "stores/a"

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

// storeCase is an export layout on a kind of store.
type storeCase struct {
	layoutCase
	kind storeKind
}

func (c storeCase) name() string { return string(c.layout) + "/" + c.kind.name }

func (c storeCase) newStore(t *testing.T) store { return c.kind.newStore(t) }

// storeCases are the export layouts on each kind of store.
var storeCases = func() []storeCase {
	var out []storeCase

	for _, l := range layoutCases {
		for _, k := range storeKinds {
			out = append(out, storeCase{layoutCase: l, kind: k})
		}
	}

	return out
}()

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
	bucket := svc.NewBucket(t)

	return store{svc: svc, bucket: bucket, open: func(t *testing.T) storagedriver.StorageDriver {
		t.Helper()

		return svc.Driver(t, bucket, s3Prefix)
	}}
}

// writeFile writes content at the slash-separated path p of the store. It
// writes beside the drivers, which refuse some paths a store can still
// hold, such as names with a space: with the file system for a directory
// and with the S3 API for a bucket.
func writeFile(t *testing.T, st store, p string, content []byte) {
	t.Helper()

	if st.dir == "" {
		st.svc.PutObject(t, st.bucket, s3Prefix+path.Join("/", p), content)
		return
	}

	name := filepath.Join(st.dir, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(name, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func removeFile(t *testing.T, st store, p string) {
	t.Helper()

	if err := st.open(t).Delete(t.Context(), path.Join("/", p)); err != nil {
		t.Fatalf("remove %s: %v", p, err)
	}
}

// exists reports whether a file or a directory with a file below it is at
// rel.
func exists(t *testing.T, st store, rel string) bool {
	t.Helper()

	_, err := st.open(t).Stat(t.Context(), path.Join("/", rel))
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
		return false
	}

	if err != nil {
		t.Fatalf("stat %s: %v", rel, err)
	}

	return true
}

// snapshot returns the content of every file of the store by
// slash-separated path. In a directory it also returns an empty value under
// "<path>/" for every directory. A bucket has no directories of its own.
func snapshot(t *testing.T, st store) map[string]string {
	t.Helper()

	if st.dir == "" {
		return bucketSnapshot(t, st)
	}

	out := map[string]string{}

	err := filepath.WalkDir(st.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(st.dir, p)
		if err != nil {
			return err
		}

		if d.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}

		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		out[filepath.ToSlash(rel)] = string(b)

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", st.dir, err)
	}

	return out
}

// bucketSnapshot reads the keys with the S3 API, because the drivers refuse
// some keys as paths.
func bucketSnapshot(t *testing.T, st store) map[string]string {
	t.Helper()

	out := map[string]string{}

	for _, key := range st.svc.Keys(t, st.bucket) {
		rel, ok := strings.CutPrefix(key, s3Prefix+"/")
		if !ok {
			t.Fatalf("key %s outside the store %s", key, s3Prefix)
		}

		out[rel] = string(st.svc.GetObject(t, st.bucket, key))
	}

	return out
}
