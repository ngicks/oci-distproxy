package modoci_test

import (
	"context"
	"path"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/modoci"
)

// TestRefDeletedDuringRead checks a ref that a delete removes between the
// read of its index.json and the read of its oci-layout. The read finds no
// ref, which is what it would find a moment later.
func TestRefDeletedDuringRead(t *testing.T) {
	dir := t.TempDir()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	inner := &deleteAfterIndexRead{StorageDriver: vrootdriver.New(vroot.Widen(fsys))}
	d := modoci.New(inner)
	img := registrytest.NewImage(t, "deleted-during-read")

	putBlob(t, d, img.Manifest)

	link := registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: name, Tag: "v1"}
	if err := d.PutContent(t.Context(), link.String(), []byte(img.ManifestDigest)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	inner.armed = true

	if _, err := d.GetContent(t.Context(), link.String()); !isBareNotFound(err) {
		t.Errorf("GetContent: %v, want a bare PathNotFoundError", err)
	}
}

// deleteAfterIndexRead removes the ref directory once it has served the
// index.json of a ref, the way a concurrent delete can.
type deleteAfterIndexRead struct {
	storagedriver.StorageDriver
	armed bool
}

func (d *deleteAfterIndexRead) GetContent(ctx context.Context, p string) ([]byte, error) {
	b, err := d.StorageDriver.GetContent(ctx, p)

	if d.armed && err == nil && path.Base(p) == "index.json" {
		d.armed = false

		if err := d.Delete(ctx, path.Dir(p)); err != nil {
			return nil, err
		}
	}

	return b, err
}
