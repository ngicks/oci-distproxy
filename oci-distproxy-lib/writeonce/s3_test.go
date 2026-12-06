package writeonce_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/writeonce"
)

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

// TestS3 runs the driver on a bucket. Object modification times have a
// granularity of a second there, so an identical write is checked by the
// calls that reached the bucket instead of by a modification time.
func TestS3(t *testing.T) {
	svc := s3.Get(t)

	newInner := func(t *testing.T) *writeCounter {
		return &writeCounter{StorageDriver: svc.Driver(t, svc.NewBucket(t), "stores/a")}
	}

	t.Run("identical writes reach nothing", func(t *testing.T) {
		ctx := t.Context()
		inner := newInner(t)
		d := writeonce.NewDriver(inner)

		putContent(t, d, tagLink, "sha256:a")
		putContent(t, inner, uploadData, "blob")

		if err := d.Move(ctx, uploadData, blobData); err != nil {
			t.Fatalf("Move to a new blob path: %v", err)
		}

		putContent(t, inner, uploadData, "blob")
		inner.writes.Store(0)

		putContent(t, d, tagLink, "sha256:a")

		if err := d.Move(ctx, uploadData, blobData); err != nil {
			t.Fatalf("Move onto existing blob data: %v", err)
		}

		if n := inner.writes.Load(); n != 0 {
			t.Errorf("identical writes made %d writes in the bucket, want none", n)
		}

		assertContent(t, inner, uploadData, "blob")
		assertContent(t, inner, blobData, "blob")
	})

	t.Run("different writes are refused", func(t *testing.T) {
		ctx := t.Context()
		inner := newInner(t)
		d := writeonce.NewDriver(inner)

		putContent(t, d, tagLink, "sha256:a")
		writeAll(t, d, "/new/file", false, "content")

		if err := d.PutContent(ctx, tagLink, []byte("sha256:b")); !errors.Is(
			err, writeonce.ErrExists,
		) {
			t.Errorf("different PutContent: error %v, want ErrExists", err)
		}

		for _, appendMode := range []bool{false, true} {
			if _, err := d.Writer(ctx, "/new/file", appendMode); !errors.Is(
				err, writeonce.ErrExists,
			) {
				t.Errorf("Writer append=%t: error %v, want ErrExists", appendMode, err)
			}
		}

		putContent(t, inner, uploadData, "other")

		if err := d.Move(ctx, uploadData, tagLink); !errors.Is(err, writeonce.ErrExists) {
			t.Errorf("Move onto an existing non-blob path: error %v, want ErrExists", err)
		}

		assertContent(t, inner, tagLink, "sha256:a")
		assertContent(t, inner, "/new/file", "content")
	})

	// The registry appends only to an upload it closed without a commit,
	// and s3-aws resumes the multipart upload of such a writer. It refuses
	// to append to a committed object.
	t.Run("uploads are exempt", func(t *testing.T) {
		ctx := t.Context()
		d := writeonce.NewDriver(newInner(t))

		w, err := d.Writer(ctx, uploadData, false)
		if err != nil {
			t.Fatalf("Writer: %v", err)
		}

		if _, err := w.Write([]byte("abc")); err != nil {
			t.Fatalf("Write: %v", err)
		}

		if err := w.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		writeAll(t, d, uploadData, true, "def")
		assertContent(t, d, uploadData, "abcdef")

		putContent(t, d, uploadAt, "first")
		putContent(t, d, uploadAt, "second")
		assertContent(t, d, uploadAt, "second")
	})

	t.Run("concurrent different writes", func(t *testing.T) {
		d := writeonce.NewDriver(newInner(t))

		const writers = 16

		errs := make([]error, writers)

		var group errgroup.Group

		for i := range writers {
			group.Go(func() error {
				errs[i] = d.PutContent(t.Context(), tagLink, []byte{byte('a' + i)})
				return nil
			})
		}

		_ = group.Wait()

		var succeeded int

		for i, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case !errors.Is(err, writeonce.ErrExists):
				t.Errorf("writer %d: error %v, want nil or ErrExists", i, err)
			}
		}

		if succeeded != 1 {
			t.Errorf("%d writers succeeded, want exactly 1", succeeded)
		}
	})
}

// writeCounter counts the calls that change the store.
type writeCounter struct {
	storagedriver.StorageDriver

	writes atomic.Int64
}

func (d *writeCounter) PutContent(ctx context.Context, p string, content []byte) error {
	d.writes.Add(1)

	return d.StorageDriver.PutContent(ctx, p, content)
}

func (d *writeCounter) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	d.writes.Add(1)

	return d.StorageDriver.Writer(ctx, p, appendMode)
}

func (d *writeCounter) Move(ctx context.Context, source, dest string) error {
	d.writes.Add(1)

	return d.StorageDriver.Move(ctx, source, dest)
}

func (d *writeCounter) Delete(ctx context.Context, p string) error {
	d.writes.Add(1)

	return d.StorageDriver.Delete(ctx, p)
}
