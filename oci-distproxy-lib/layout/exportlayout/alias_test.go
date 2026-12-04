package exportlayout_test

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

const repo = "docker.io/library/ubuntu"

// aliasCases are the export layouts with the store path of a pool blob.
var aliasCases = []struct {
	layout   exportlayout.Layout
	poolFile func(digest.Digest) string
}{
	{exportlayout.ModifiedOci, func(d digest.Digest) string {
		return filepath.Join("blobs", d.Algorithm().String(), d.Encoded())
	}},
	{exportlayout.Flat, func(d digest.Digest) string {
		return d.Algorithm().String() + "_" + d.Encoded()
	}},
}

func TestAliasLinkStoresSecondPoolFile(t *testing.T) {
	for _, c := range aliasCases {
		t.Run(string(c.layout), func(t *testing.T) {
			var logs bytes.Buffer

			dir := t.TempDir()
			d := newExport(t, newOsDriver(t, dir), c.layout, &logs)
			content := []byte("aliased layer")
			canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

			putPool(t, d, content)
			assertLinkMissing(t, d, layerLink(alias))

			for range 2 {
				if err := d.PutContent(
					t.Context(),
					layerLink(alias),
					[]byte(canonical),
				); err != nil {
					t.Fatalf("PutContent alias link: %v", err)
				}
			}

			aliasFile := filepath.Join(dir, c.poolFile(alias))
			assertFileContent(t, aliasFile, content)
			assertLink(t, d, layerLink(alias), alias)

			if n := strings.Count(logs.String(), "stored twice"); n != 1 {
				t.Errorf("warnings: %d in %q, want 1", n, logs.String())
			}

			before, err := os.Stat(aliasFile)
			if err != nil {
				t.Fatalf("stat: %v", err)
			}

			// A new driver on the directory knows the alias from the pool alone,
			// and a repeated write leaves the file as it is.
			d = newExport(t, newOsDriver(t, dir), c.layout, &logs)
			assertLink(t, d, layerLink(alias), alias)

			if err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical)); err != nil {
				t.Fatalf("PutContent alias link after restart: %v", err)
			}

			if after, err := os.Stat(aliasFile); err != nil || !os.SameFile(before, after) {
				t.Errorf(
					"alias file after a repeated write: %v, %v, want the same file",
					after,
					err,
				)
			}
		})
	}
}

func TestAliasLinkWithoutCanonical(t *testing.T) {
	for _, c := range aliasCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()
			d := newExport(t, newOsDriver(t, dir), c.layout, io.Discard)
			content := []byte("never stored")
			canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

			err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical))
			if err == nil || !strings.Contains(err.Error(), canonical.String()) {
				t.Errorf("PutContent: %v, want an error naming %s", err, canonical)
			}

			assertNoFile(t, filepath.Join(dir, c.poolFile(alias)))
			assertLinkMissing(t, d, layerLink(alias))
		})
	}
}

// TestAliasDeleteMarksIndependent checks that the delete marks of the two
// digests of one blob are apart.
func TestAliasDeleteMarksIndependent(t *testing.T) {
	for _, c := range aliasCases {
		t.Run(string(c.layout), func(t *testing.T) {
			d := newExport(t, newOsDriver(t, t.TempDir()), c.layout, io.Discard)
			content := []byte("deleted by one digest")
			canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

			putPool(t, d, content)

			if err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical)); err != nil {
				t.Fatalf("PutContent alias link: %v", err)
			}

			for _, pair := range [][2]digest.Digest{{alias, canonical}, {canonical, alias}} {
				deleted, kept := pair[0], pair[1]

				if err := d.Delete(t.Context(), layerLink(deleted)); err != nil {
					t.Fatalf("Delete %s: %v", deleted, err)
				}

				assertLinkMissing(t, d, layerLink(deleted))
				assertLink(t, d, layerLink(kept), kept)

				if err := d.PutContent(
					t.Context(),
					layerLink(deleted),
					[]byte(deleted),
				); err != nil {
					t.Fatalf("PutContent %s: %v", deleted, err)
				}
			}
		})
	}
}

func newOsDriver(t *testing.T, dir string) storagedriver.StorageDriver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}

func newExport(
	t *testing.T,
	inner storagedriver.StorageDriver,
	layout exportlayout.Layout,
	logs io.Writer,
) storagedriver.StorageDriver {
	t.Helper()

	logger := slog.New(slog.NewTextHandler(logs, nil))

	d, _, err := exportlayout.New(t.Context(), inner, layout, exportlayout.WithLogger(logger))
	if err != nil {
		t.Fatalf("exportlayout.New: %v", err)
	}

	return d
}

func putPool(t *testing.T, d storagedriver.StorageDriver, content []byte) {
	t.Helper()

	dgst := digest.FromBytes(content)
	p := rp.Path{Kind: rp.KindBlobData, Digest: dgst}.String()

	if err := d.PutContent(t.Context(), p, content); err != nil {
		t.Fatalf("PutContent blob: %v", err)
	}

	if err := d.PutContent(t.Context(), layerLink(dgst), []byte(dgst)); err != nil {
		t.Fatalf("PutContent layer link: %v", err)
	}
}

func layerLink(dgst digest.Digest) string {
	return rp.Path{Kind: rp.KindLayerLink, Name: repo, Digest: dgst}.String()
}

func assertLink(t *testing.T, d storagedriver.StorageDriver, link string, want digest.Digest) {
	t.Helper()

	got, err := d.GetContent(t.Context(), link)
	if err != nil || string(got) != want.String() {
		t.Errorf("GetContent %s = %q, %v, want %q", link, got, err, want)
	}
}

func assertLinkMissing(t *testing.T, d storagedriver.StorageDriver, link string) {
	t.Helper()

	_, err := d.GetContent(t.Context(), link)
	// The registry type-switches without unwrapping.
	if reflect.TypeOf(err) != reflect.TypeFor[storagedriver.PathNotFoundError]() {
		t.Errorf("GetContent %s: %v, want a bare PathNotFoundError", link, err)
	}
}

func assertFileContent(t *testing.T, p string, want []byte) {
	t.Helper()

	got, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("%s: %d bytes, %v, want %d identical bytes", p, len(got), err, len(want))
	}
}

func assertNoFile(t *testing.T, p string) {
	t.Helper()

	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s: %v, want not exist", p, err)
	}
}
