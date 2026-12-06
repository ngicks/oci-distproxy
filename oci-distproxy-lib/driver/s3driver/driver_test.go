package s3driver_test

import (
	"errors"
	"slices"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/testsuites"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3impl"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
)

// TestDriverSuite needs TMPDIR on a disk outside short mode: the suite
// writes a 5 GiB stream, which the posix backend keeps as a file.
func TestDriverSuite(t *testing.T) {
	svc := s3test.Start(t)
	bucket := svc.NewBucket(t)

	testsuites.Driver(t, func() (storagedriver.StorageDriver, error) {
		return s3impl.New(t.Context(), svc.Params(bucket, "suite/root"))
	}, false)
}

func TestExactStat(t *testing.T) {
	svc := s3test.Start(t)

	for _, prefix := range []string{"", "store/a"} {
		t.Run("prefix="+prefix, func(t *testing.T) {
			newDriver := func(t *testing.T) storagedriver.StorageDriver {
				return svc.Driver(t, svc.NewBucket(t), prefix)
			}

			t.Run("key prefix of a file is not found", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/refset.json", "{}")
				wantNotFound(t, d, "/refs")
				wantFile(t, d, "/refset.json", 2)
			})

			t.Run("key prefix of a temporary sibling is not found", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/sha256_ccc.ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp", "x")
				wantNotFound(t, d, "/sha256_ccc")
			})

			t.Run("directory with a child is a directory", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/refset.json", "{}")
				put(t, d, "/refs/x", "x")
				wantDir(t, d, "/refs")
			})

			t.Run("directory of a deleted child is not found", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/refs/x", "x")

				if err := d.Delete(t.Context(), "/refs/x"); err != nil {
					t.Fatalf("Delete: %v", err)
				}

				wantNotFound(t, d, "/refs")
			})

			t.Run("file passes through", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/a/f", "hello")
				wantFile(t, d, "/a/f", 5)
			})

			t.Run("root of an empty store is a directory", func(t *testing.T) {
				wantDir(t, newDriver(t), "/")
			})

			t.Run("root of a store is a directory", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/refset.json", "{}")
				wantDir(t, d, "/")
			})

			t.Run("walk lists only real entries", func(t *testing.T) {
				d := newDriver(t)
				put(t, d, "/refset.json", "{}")
				put(t, d, "/refs/a/b", "x")

				want := []string{"/refs", "/refs/a", "/refs/a/b", "/refset.json"}
				if got := walk(t, d, "/"); !slices.Equal(got, want) {
					t.Errorf("Walk /: got %v, want %v", got, want)
				}

				want = []string{"/refs/a", "/refs/a/b"}
				if got := walk(t, d, "/refs"); !slices.Equal(got, want) {
					t.Errorf("Walk /refs: got %v, want %v", got, want)
				}

				// s3-aws walks a missing path without a callback and without
				// an error, unlike the fallback walk of other drivers.
				if got := walk(t, d, "/missing"); len(got) != 0 {
					t.Errorf("Walk /missing: got %v, want nothing", got)
				}
			})
		})
	}
}

func put(t *testing.T, d storagedriver.StorageDriver, path, content string) {
	t.Helper()

	if err := d.PutContent(t.Context(), path, []byte(content)); err != nil {
		t.Fatalf("PutContent %s: %v", path, err)
	}
}

func wantNotFound(t *testing.T, d storagedriver.StorageDriver, path string) {
	t.Helper()

	fi, err := d.Stat(t.Context(), path)
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); !ok {
		t.Errorf("Stat %s: got (%v, %v), want PathNotFoundError", path, fi, err)
	}
}

func wantDir(t *testing.T, d storagedriver.StorageDriver, path string) {
	t.Helper()

	fi, err := d.Stat(t.Context(), path)
	if err != nil {
		t.Fatalf("Stat %s: %v", path, err)
	}

	if !fi.IsDir() || fi.Path() != path {
		t.Errorf("Stat %s: got dir=%v path=%q, want a directory", path, fi.IsDir(), fi.Path())
	}
}

func wantFile(t *testing.T, d storagedriver.StorageDriver, path string, size int64) {
	t.Helper()

	fi, err := d.Stat(t.Context(), path)
	if err != nil {
		t.Fatalf("Stat %s: %v", path, err)
	}

	if fi.IsDir() || fi.Path() != path || fi.Size() != size || fi.ModTime().IsZero() {
		t.Errorf("Stat %s: got dir=%v path=%q size=%d mtime=%v, want a file of %d bytes",
			path, fi.IsDir(), fi.Path(), fi.Size(), fi.ModTime(), size)
	}
}

func walk(t *testing.T, d storagedriver.StorageDriver, from string) []string {
	t.Helper()

	var got []string

	err := d.Walk(t.Context(), from, func(fi storagedriver.FileInfo) error {
		got = append(got, fi.Path())
		return nil
	})
	if err != nil {
		t.Fatalf("Walk %s: %v", from, err)
	}

	return got
}
