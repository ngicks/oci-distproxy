package vrootdriver_test

import (
	"bytes"
	"io"
	"io/fs"
	"slices"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/testsuites"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/memfs"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
)

func newOsFs(t *testing.T) vroot.Fs[vroot.File] {
	t.Helper()

	fsys, err := osfs.NewFs(t.TempDir())
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vroot.Widen(fsys)
}

func TestDriverSuiteOsFs(t *testing.T) {
	fsys := newOsFs(t)

	testsuites.Driver(t, func() (storagedriver.StorageDriver, error) {
		return vrootdriver.New(fsys), nil
	}, false)
}

func TestDriverSuiteMemFs(t *testing.T) {
	// Outside short mode the suite writes a 5 GiB stream, and memfs keeps every byte in
	// process memory.
	if !testing.Short() {
		t.Skip("memfs suite needs -short: the full suite holds a 5 GiB file in memory")
	}

	fsys := memfs.New("mem")

	testsuites.Driver(t, func() (storagedriver.StorageDriver, error) {
		return vrootdriver.New(fsys), nil
	}, false)
}

func TestDriverSuiteWriteBuffer(t *testing.T) {
	if !testing.Short() {
		t.Skip("memfs suite needs -short: the full suite holds a 5 GiB file in memory")
	}

	fsys := memfs.New("mem")

	testsuites.Driver(t, func() (storagedriver.StorageDriver, error) {
		return vrootdriver.New(fsys, vrootdriver.WithWriteBufferSize(4<<20)), nil
	}, false)
}

func TestDriverWriteBufferJoinsWrites(t *testing.T) {
	ctx := t.Context()

	var sizes []int

	d := vrootdriver.New(
		writeSizesFs{Fs: newOsFs(t), sizes: &sizes},
		vrootdriver.WithWriteBufferSize(1<<20),
	)

	w, err := d.Writer(ctx, "/blob", false)
	if err != nil {
		t.Fatal(err)
	}

	piece := bytes.Repeat([]byte("x"), 32<<10)
	for range 3 * 32 {
		if _, err := w.Write(piece); err != nil {
			t.Fatal(err)
		}
	}

	if err := w.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if want := []int{1 << 20, 1 << 20, 1 << 20}; !slices.Equal(sizes, want) {
		t.Errorf("writes of the file = %v, want %v", sizes, want)
	}
}

func TestDriverWriteBufferSizes(t *testing.T) {
	const size = 64 << 10

	for _, tc := range []struct {
		name   string
		size   int
		pieces []int
		want   []int
	}{
		{"write larger than the buffer", size, []int{size + 1}, []int{size + 1}},
		{"buffer size and a tail", size, repeat(1<<10, 64+3), []int{size, 3 << 10}},
		{"small write", size, []int{10}, []int{10}},
		{"size 0 keeps the default", 0, repeat(1<<10, 8), []int{4096, 4096}},
		{"negative size keeps the default", -1, repeat(1<<10, 8), []int{4096, 4096}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fsys := newOsFs(t)

			var sizes []int

			d := vrootdriver.New(
				writeSizesFs{Fs: fsys, sizes: &sizes},
				vrootdriver.WithWriteBufferSize(tc.size),
			)

			w, err := d.Writer(ctx, "/blob", false)
			if err != nil {
				t.Fatal(err)
			}

			var written []byte

			for i, n := range tc.pieces {
				piece := bytes.Repeat([]byte{byte('a' + i%26)}, n)
				written = append(written, piece...)

				if _, err := w.Write(piece); err != nil {
					t.Fatal(err)
				}
			}

			if err := w.Commit(ctx); err != nil {
				t.Fatal(err)
			}

			if err := w.Close(); err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(sizes, tc.want) {
				t.Errorf("writes of the file = %v, want %v", sizes, tc.want)
			}

			got, err := d.GetContent(ctx, "/blob")
			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(got, written) {
				t.Errorf(
					"content of %d bytes differs from the %d bytes written",
					len(got),
					len(written),
				)
			}
		})
	}
}

func TestDriverWriteBufferCancel(t *testing.T) {
	ctx := t.Context()

	var sizes []int

	d := vrootdriver.New(
		writeSizesFs{Fs: newOsFs(t), sizes: &sizes},
		vrootdriver.WithWriteBufferSize(1<<20),
	)

	w, err := d.Writer(ctx, "/blob", false)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Write([]byte("unflushed")); err != nil {
		t.Fatal(err)
	}

	if err := w.Cancel(ctx); err != nil {
		t.Fatal(err)
	}

	if len(sizes) != 0 {
		t.Errorf("writes of the cancelled file = %v, want none", sizes)
	}

	if _, err := d.Stat(ctx, "/blob"); err == nil {
		t.Error("the cancelled file exists")
	}
}

func repeat(n, count int) []int {
	return slices.Repeat([]int{n}, count)
}

// writeSizesFs records the size of each write to a file it opens.
type writeSizesFs struct {
	vroot.Fs[vroot.File]
	sizes *[]int
}

func (f writeSizesFs) OpenFile(name string, flag int, perm fs.FileMode) (vroot.File, error) {
	file, err := f.Fs.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}

	return writeSizesFile{File: file, sizes: f.sizes}, nil
}

type writeSizesFile struct {
	vroot.File
	sizes *[]int
}

func (f writeSizesFile) Write(p []byte) (int, error) {
	*f.sizes = append(*f.sizes, len(p))
	return f.File.Write(p)
}

func TestDriverReadOnlyFs(t *testing.T) {
	ctx := t.Context()
	fsys := newOsFs(t)
	content := []byte("hello")

	if err := vrootdriver.New(fsys).PutContent(ctx, "/a/b", content); err != nil {
		t.Fatalf("PutContent on writable fs: %v", err)
	}

	d := vrootdriver.New(vroot.Widen(vroot.NewReadOnlyFs(fsys)))

	if err := d.PutContent(ctx, "/a/c", content); err == nil {
		t.Error("PutContent: expected an error, got nil")
	}

	if _, err := d.Writer(ctx, "/a/b", true); err == nil {
		t.Error("Writer: expected an error, got nil")
	}

	if err := d.Move(ctx, "/a/b", "/a/d"); err == nil {
		t.Error("Move: expected an error, got nil")
	}

	if err := d.Delete(ctx, "/a/b"); err == nil {
		t.Error("Delete: expected an error, got nil")
	}

	got, err := d.GetContent(ctx, "/a/b")
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}

	if !bytes.Equal(got, content) {
		t.Errorf("GetContent: got %q, want %q", got, content)
	}

	r, err := d.Reader(ctx, "/a/b", 1)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	defer func() { _ = r.Close() }()

	got, err = io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if !bytes.Equal(got, content[1:]) {
		t.Errorf("Reader: got %q, want %q", got, content[1:])
	}

	keys, err := d.List(ctx, "/a")
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(keys) != 1 || keys[0] != "/a/b" {
		t.Errorf("List: got %v, want [/a/b]", keys)
	}
}
