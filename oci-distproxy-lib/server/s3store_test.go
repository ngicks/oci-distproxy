package server_test

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
)

// s3Prefix is the key prefix of every store in a bucket, so the tests also
// cover a store that does not sit at the bucket root.
const s3Prefix = "stores/a"

// s3Store is a store below s3Prefix in a bucket of its own.
//
// Every inner driver reports its calls to one recorder. An object store
// keeps no file identity, and its modification times have a granularity
// of a second, so writes come from the calls that reached the bucket.
type s3Store struct {
	svc    *s3test.Service
	bucket string
	rec    *callRecorder
}

func newS3Store(t *testing.T) testStore {
	t.Helper()

	svc := s3.Get(t)

	return s3Store{svc: svc, bucket: svc.NewBucket(t), rec: &callRecorder{}}
}

func (s s3Store) inner(t *testing.T) storagedriver.StorageDriver {
	t.Helper()

	return &recordingDriver{StorageDriver: s.raw(t, s3Prefix), rec: s.rec}
}

func (s s3Store) raw(t *testing.T, prefix string) storagedriver.StorageDriver {
	t.Helper()

	return s.svc.Driver(t, s.bucket, prefix)
}

func (s s3Store) files(t *testing.T) map[string][]byte {
	t.Helper()

	out := map[string][]byte{}

	for key, content := range walkContent(t, s.raw(t, s3Prefix)) {
		if !isUploadPath(key) {
			out[strings.TrimPrefix(key, "/")] = content
		}
	}

	return out
}

func (s s3Store) writes(t *testing.T, fn func()) []string {
	t.Helper()

	before := s.files(t)

	s.rec.reset()
	fn()

	written := map[string]bool{}

	for _, p := range s.rec.paths() {
		if !isUploadPath(p) {
			written[strings.TrimPrefix(p, "/")] = true
		}
	}

	// A change that bypassed the recorder still shows in the content.
	after := s.files(t)
	for p, b := range before {
		if a, ok := after[p]; !ok || !bytes.Equal(a, b) {
			written[p] = true
		}
	}

	for p := range after {
		if _, ok := before[p]; !ok {
			written[p] = true
		}
	}

	return slices.Sorted(maps.Keys(written))
}

// bucketKeys returns every key of the bucket of st, uploads included.
func bucketKeys(t *testing.T, st s3Store) []string {
	t.Helper()

	keys := slices.Collect(maps.Keys(walkContent(t, st.raw(t, ""))))
	for i, k := range keys {
		keys[i] = strings.TrimPrefix(k, "/")
	}

	slices.Sort(keys)

	return keys
}

// walkContent reads every file below the root of d by driver path.
func walkContent(t *testing.T, d storagedriver.StorageDriver) map[string][]byte {
	t.Helper()

	out := map[string][]byte{}

	err := d.Walk(t.Context(), "/", func(fi storagedriver.FileInfo) error {
		if fi.IsDir() {
			return nil
		}

		content, err := d.GetContent(t.Context(), fi.Path())
		if err != nil {
			return err
		}

		out[fi.Path()] = content

		return nil
	})
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); ok {
		return out
	}

	if err != nil {
		t.Fatalf("walk the store: %v", err)
	}

	return out
}

// isUploadPath reports whether a driver path lies in the uploads in
// progress: .uploads of the export layouts and _uploads of the registry
// layout.
func isUploadPath(p string) bool {
	return strings.HasPrefix(p, "/.uploads/") || strings.HasPrefix(p, ".uploads/") ||
		strings.Contains(p, "/_uploads/")
}

// assertBucketHoldsOnlyStore checks that the bucket of an s3 store holds
// the files of the store below s3Prefix and no other key: no upload in
// progress and no temporary file. It checks nothing for other stores.
func assertBucketHoldsOnlyStore(t *testing.T, st testStore) {
	t.Helper()

	s, ok := st.(s3Store)
	if !ok {
		return
	}

	var want []string
	for p := range s.files(t) {
		want = append(want, s3Prefix+"/"+p)
	}

	slices.Sort(want)

	if got := bucketKeys(t, s); !slices.Equal(got, want) {
		t.Errorf("bucket keys:\n%v\nwant\n%v", got, want)
	}
}
