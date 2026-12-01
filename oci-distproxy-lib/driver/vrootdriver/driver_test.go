package vrootdriver_test

import (
	"bytes"
	"context"
	"io"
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

func TestDriverReadOnlyFs(t *testing.T) {
	ctx := context.Background()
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
