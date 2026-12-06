package exportlayout_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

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
		return "blobs/" + d.Algorithm().String() + "/" + d.Encoded()
	}},
	{exportlayout.Flat, func(d digest.Digest) string {
		return d.Algorithm().String() + "_" + d.Encoded()
	}},
}

func TestAliasLinkStoresSecondPoolFile(t *testing.T) {
	for _, c := range aliasCases {
		t.Run(string(c.layout), func(t *testing.T) {
			forEachStore(t, func(t *testing.T, st store) {
				testAliasLinkStoresSecondPoolFile(t, st, c.layout, c.poolFile)
			})
		})
	}
}

func testAliasLinkStoresSecondPoolFile(
	t *testing.T,
	st store,
	layout exportlayout.Layout,
	poolFile func(digest.Digest) string,
) {
	var logs bytes.Buffer

	d := newExport(t, st.open(t), layout, &logs)
	content := []byte("aliased layer")
	canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

	putPool(t, d, content)
	assertLinkMissing(t, d, layerLink(alias))

	for range 2 {
		if err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical)); err != nil {
			t.Fatalf("PutContent alias link: %v", err)
		}
	}

	assertFile(t, st, poolFile(alias), string(content))
	assertLink(t, d, layerLink(alias), alias)

	if n := strings.Count(logs.String(), "stored twice"); n != 1 {
		t.Errorf("warnings: %d in %q, want 1", n, logs.String())
	}

	// A new driver on the store knows the alias from the pool alone, and a
	// repeated write changes nothing below it.
	inner := &writeCounter{StorageDriver: st.open(t)}
	d = newExport(t, inner, layout, &logs)
	assertLink(t, d, layerLink(alias), alias)

	if err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical)); err != nil {
		t.Fatalf("PutContent alias link after restart: %v", err)
	}

	if n := inner.writes.Load(); n != 0 {
		t.Errorf("a repeated write of the alias link made %d writes, want none", n)
	}
}

func TestAliasLinkWithoutCanonical(t *testing.T) {
	for _, c := range aliasCases {
		t.Run(string(c.layout), func(t *testing.T) {
			forEachStore(t, func(t *testing.T, st store) {
				d := newExport(t, st.open(t), c.layout, io.Discard)
				content := []byte("never stored")
				canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

				err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical))
				if err == nil || !strings.Contains(err.Error(), canonical.String()) {
					t.Errorf("PutContent: %v, want an error naming %s", err, canonical)
				}

				if exists(t, st, c.poolFile(alias)) {
					t.Errorf("%s exists", c.poolFile(alias))
				}

				assertLinkMissing(t, d, layerLink(alias))
			})
		})
	}
}

// TestAliasDeleteMarksIndependent checks that the delete marks of the two
// digests of one blob are apart.
func TestAliasDeleteMarksIndependent(t *testing.T) {
	for _, c := range aliasCases {
		t.Run(string(c.layout), func(t *testing.T) {
			forEachStore(t, func(t *testing.T, st store) {
				d := newExport(t, st.open(t), c.layout, io.Discard)
				content := []byte("deleted by one digest")
				canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

				putPool(t, d, content)

				if err := d.PutContent(
					t.Context(),
					layerLink(alias),
					[]byte(canonical),
				); err != nil {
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
		})
	}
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
