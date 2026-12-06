package writeonce_test

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/memfs"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/writeonce"
)

const (
	repoDir    = "/docker/registry/v2/repositories/docker.io/library/ubuntu"
	tagLink    = repoDir + "/_manifests/tags/v1/current/link"
	uploadData = repoDir + "/_uploads/id/data"
	uploadAt   = repoDir + "/_uploads/id/startedat"
	blobData   = "/docker/registry/v2/blobs/sha256/88/" +
		"88d4266fd4e6338d13b845fcf289579d209c897823b9217da3e161936f031589/data"
)

func TestPutContent(t *testing.T) {
	for name, fsys := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			inner := vrootdriver.New(fsys)
			d := writeonce.NewDriver(inner)

			if err := d.PutContent(ctx, tagLink, []byte("sha256:a")); err != nil {
				t.Fatalf("first PutContent: %v", err)
			}

			backdate(t, fsys, tagLink)
			before := stat(t, inner, tagLink)

			if err := d.PutContent(ctx, tagLink, []byte("sha256:a")); err != nil {
				t.Fatalf("identical PutContent: %v", err)
			}

			if after := stat(t, inner, tagLink); !after.ModTime().Equal(before.ModTime()) {
				t.Errorf(
					"identical PutContent: mtime %v, want unchanged %v",
					after.ModTime(),
					before.ModTime(),
				)
			}

			err := d.PutContent(ctx, tagLink, []byte("sha256:b"))
			if !errors.Is(err, writeonce.ErrExists) {
				t.Errorf("different PutContent: error %v, want ErrExists", err)
			}

			assertContent(t, inner, tagLink, "sha256:a")
		})
	}
}

func TestUploadsExempt(t *testing.T) {
	for name, fsys := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			inner := vrootdriver.New(fsys)
			d := writeonce.NewDriver(inner)

			for _, content := range []string{"first", "second"} {
				if err := d.PutContent(ctx, uploadAt, []byte(content)); err != nil {
					t.Fatalf("PutContent %q: %v", content, err)
				}
			}

			assertContent(t, inner, uploadAt, "second")

			writeAll(t, d, uploadData, false, "abc")
			writeAll(t, d, uploadData, true, "def")
			assertContent(t, inner, uploadData, "abcdef")

			writeAll(t, d, uploadData, false, "xyz")
			assertContent(t, inner, uploadData, "xyz")

			putContent(t, inner, "/scratch/source", "moved")

			if err := d.Move(ctx, "/scratch/source", uploadData); err != nil {
				t.Fatalf("Move onto existing upload data: %v", err)
			}

			assertContent(t, inner, uploadData, "moved")
		})
	}
}

func TestTagNamedUploadsNotExempt(t *testing.T) {
	const uploadsTagLink = repoDir + "/_manifests/tags/_uploads/current/link"

	for name, fsys := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			d := writeonce.NewDriver(vrootdriver.New(fsys))

			if err := d.PutContent(ctx, uploadsTagLink, []byte("sha256:a")); err != nil {
				t.Fatalf("first PutContent: %v", err)
			}

			err := d.PutContent(ctx, uploadsTagLink, []byte("sha256:b"))
			if !errors.Is(err, writeonce.ErrExists) {
				t.Errorf("different PutContent: error %v, want ErrExists", err)
			}
		})
	}
}

func TestWriter(t *testing.T) {
	for name, fsys := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			inner := vrootdriver.New(fsys)
			d := writeonce.NewDriver(inner)

			writeAll(t, d, "/new/file", false, "content")
			assertContent(t, inner, "/new/file", "content")

			for _, appendMode := range []bool{false, true} {
				_, err := d.Writer(ctx, "/new/file", appendMode)
				if !errors.Is(err, writeonce.ErrExists) {
					t.Errorf("Writer append=%t on an existing path: error %v, want ErrExists",
						appendMode, err)
				}
			}

			assertContent(t, inner, "/new/file", "content")
		})
	}
}

func TestMove(t *testing.T) {
	for name, fsys := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			inner := vrootdriver.New(fsys)
			d := writeonce.NewDriver(inner)

			putContent(t, inner, uploadData, "blob")

			if err := d.Move(ctx, uploadData, blobData); err != nil {
				t.Fatalf("Move to a new blob path: %v", err)
			}

			assertContent(t, inner, blobData, "blob")

			backdate(t, fsys, blobData)
			before := stat(t, inner, blobData)

			putContent(t, inner, uploadData, "blob")

			if err := d.Move(ctx, uploadData, blobData); err != nil {
				t.Fatalf("Move onto existing blob data: %v", err)
			}

			if after := stat(t, inner, blobData); !after.ModTime().Equal(before.ModTime()) {
				t.Errorf("Move onto existing blob data: mtime %v, want unchanged %v",
					after.ModTime(), before.ModTime())
			}

			assertContent(t, inner, uploadData, "blob")

			putContent(t, inner, tagLink, "sha256:a")

			err := d.Move(ctx, uploadData, tagLink)
			if !errors.Is(err, writeonce.ErrExists) {
				t.Errorf("Move onto an existing non-blob path: error %v, want ErrExists", err)
			}

			assertContent(t, inner, tagLink, "sha256:a")
		})
	}
}

func TestDelete(t *testing.T) {
	ctx := t.Context()
	inner := vrootdriver.New(newOsFs(t))
	d := writeonce.NewDriver(inner)

	putContent(t, inner, tagLink, "sha256:a")

	if err := d.Delete(ctx, tagLink); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := d.PutContent(ctx, tagLink, []byte("sha256:b")); err != nil {
		t.Fatalf("PutContent after Delete: %v", err)
	}

	assertContent(t, inner, tagLink, "sha256:b")
}

func TestNotFoundPassesThrough(t *testing.T) {
	ctx := t.Context()
	d := writeonce.NewDriver(vrootdriver.New(newOsFs(t)))

	// The registry recognises missing paths with type switches, so the error
	// must not be wrapped.
	_, err := d.Stat(ctx, "/missing")
	if reflect.TypeOf(err) != reflect.TypeFor[storagedriver.PathNotFoundError]() {
		t.Errorf("Stat missing: error %T %v, want a bare PathNotFoundError", err, err)
	}

	err = d.Move(ctx, "/missing", blobData)
	if reflect.TypeOf(err) != reflect.TypeFor[storagedriver.PathNotFoundError]() {
		t.Errorf("Move missing source: error %T %v, want a bare PathNotFoundError", err, err)
	}
}

func TestReadOnlyInner(t *testing.T) {
	ctx := t.Context()
	fsys := newOsFs(t)
	putContent(t, vrootdriver.New(fsys), tagLink, "sha256:a")

	d := writeonce.NewDriver(vrootdriver.New(vroot.Widen(vroot.NewReadOnlyFs(fsys))))

	// An identical write needs no write, so the read-only inner is not asked.
	if err := d.PutContent(ctx, tagLink, []byte("sha256:a")); err != nil {
		t.Errorf("identical PutContent: %v", err)
	}

	err := d.PutContent(ctx, "/new/link", []byte("x"))
	if err == nil || errors.Is(err, writeonce.ErrExists) {
		t.Errorf("new PutContent on read-only inner: error %v, want the inner error", err)
	}

	if _, err := d.Writer(ctx, uploadData, false); err == nil {
		t.Error("Writer on read-only inner: expected an error, got nil")
	}

	if err := d.Delete(ctx, tagLink); err == nil {
		t.Error("Delete on read-only inner: expected an error, got nil")
	}
}

func TestConcurrentDifferentWrites(t *testing.T) {
	ctx := t.Context()
	inner := vrootdriver.New(newOsFs(t))
	d := writeonce.NewDriver(inner)

	const writers = 16

	errs := make([]error, writers)

	var group errgroup.Group

	for i := range writers {
		group.Go(func() error {
			errs[i] = d.PutContent(ctx, tagLink, []byte{byte('a' + i)})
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
}

func filesystems(t *testing.T) map[string]vroot.Fs[vroot.File] {
	t.Helper()

	return map[string]vroot.Fs[vroot.File]{
		"osfs":  newOsFs(t),
		"memfs": memfs.New("mem"),
	}
}

func newOsFs(t *testing.T) vroot.Fs[vroot.File] {
	t.Helper()

	fsys, err := osfs.NewFs(t.TempDir())
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vroot.Widen(fsys)
}

// backdate sets the modification time of the driver path p far into the past,
// so that any later write shows up as a changed modification time regardless
// of the clock granularity of fsys.
func backdate(t *testing.T, fsys vroot.Fs[vroot.File], p string) {
	t.Helper()

	past := time.Unix(0, 0)
	name := filepath.FromSlash(strings.TrimPrefix(p, "/"))

	if err := fsys.Chtimes(name, past, past); err != nil {
		t.Fatalf("Chtimes %s: %v", p, err)
	}
}

func stat(t *testing.T, d storagedriver.StorageDriver, p string) storagedriver.FileInfo {
	t.Helper()

	fi, err := d.Stat(t.Context(), p)
	if err != nil {
		t.Fatalf("Stat %s: %v", p, err)
	}

	return fi
}

func putContent(t *testing.T, d storagedriver.StorageDriver, p, content string) {
	t.Helper()

	if err := d.PutContent(t.Context(), p, []byte(content)); err != nil {
		t.Fatalf("PutContent %s: %v", p, err)
	}
}

func assertContent(t *testing.T, d storagedriver.StorageDriver, p, want string) {
	t.Helper()

	got, err := d.GetContent(t.Context(), p)
	if err != nil {
		t.Fatalf("GetContent %s: %v", p, err)
	}

	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("%s holds %q, want %q", p, got, want)
	}
}

func writeAll(
	t *testing.T,
	d storagedriver.StorageDriver,
	p string,
	appendMode bool,
	content string,
) {
	t.Helper()

	ctx := t.Context()

	w, err := d.Writer(ctx, p, appendMode)
	if err != nil {
		t.Fatalf("Writer %s append=%t: %v", p, appendMode, err)
	}

	if _, err := io.WriteString(w, content); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}

	if err := w.Commit(ctx); err != nil {
		t.Fatalf("commit %s: %v", p, err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close %s: %v", p, err)
	}
}
