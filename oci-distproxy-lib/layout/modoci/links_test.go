package modoci_test

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencontainers/go-digest"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

func TestLayerLinkDeleteMarks(t *testing.T) {
	d, dir := newDriver(t)
	content := []byte("layer")
	dgst := digest.FromBytes(content)

	putBlob(t, d, content)

	linkA := layerLink(name, dgst)
	linkB := layerLink(otherName, dgst)

	// The pool alone makes the blob present in every repository.
	assertLayerLink(t, d, linkA, dgst)
	assertLayerLink(t, d, linkB, dgst)

	if err := d.Delete(t.Context(), linkA); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	for _, p := range []string{linkA, path.Dir(linkA)} {
		if _, err := d.Stat(t.Context(), p); !isBareNotFound(err) {
			t.Errorf("Stat %s after delete: %v, want a bare PathNotFoundError", p, err)
		}
	}

	if err := d.Delete(t.Context(), linkA); !isBareNotFound(err) {
		t.Errorf("second Delete: %v, want a bare PathNotFoundError", err)
	}

	assertLayerLink(t, d, linkB, dgst)
	assertFile(t, dir, "blobs/sha256/"+dgst.Encoded(), string(content))

	if err := d.PutContent(t.Context(), linkA, []byte(dgst)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	assertLayerLink(t, d, linkA, dgst)

	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != "blobs" {
		t.Errorf("store holds %v, want blobs only", entries)
	}

	// A fresh driver on the same store forgets the mark.
	if err := d.Delete(t.Context(), linkA); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	assertLayerLink(t, newDriverOn(t, dir), linkA, dgst)
}

// TestLayerLinkAlias checks that an alias link reads as its own digest once
// the pool holds the blob under it too.
func TestLayerLinkAlias(t *testing.T) {
	d, dir := newDriver(t)
	content := []byte("aliased")
	canonical := digest.FromBytes(content)
	alias := digest.SHA512.FromBytes(content)

	putBlob(t, d, content)

	if _, err := d.GetContent(t.Context(), layerLink(name, alias)); !isBareNotFound(err) {
		t.Errorf("GetContent of the alias before linking: %v, want not found", err)
	}

	if err := d.PutContent(t.Context(), layerLink(name, alias), []byte(canonical)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	assertLayerLink(t, d, layerLink(name, alias), alias)
	assertFile(t, dir, "blobs/sha512/"+alias.Encoded(), string(content))
}

func TestLayerLinksConcurrent(t *testing.T) {
	d, _ := newDriver(t)
	content := []byte("concurrent")
	dgst := digest.FromBytes(content)

	putBlob(t, d, content)

	var g errgroup.Group

	for i := range 8 {
		g.Go(func() error {
			link := layerLink(name, dgst)
			if i%2 == 0 {
				_ = d.Delete(t.Context(), link)
			} else if err := d.PutContent(t.Context(), link, []byte(dgst)); err != nil {
				return err
			}

			_, _ = d.GetContent(t.Context(), link)

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		t.Fatalf("PutContent: %v", err)
	}
}

// TestRefWriteDeleteConcurrent checks that racing writes and deletes of one
// ref leave it either complete or absent.
func TestRefWriteDeleteConcurrent(t *testing.T) {
	d, dir := newDriver(t)
	img := registrytest.NewImage(t, "race")

	putBlob(t, d, img.Manifest)

	link := registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: name, Tag: "v1"}
	tagDir := registrypath.Path{Kind: registrypath.KindTagDir, Name: name, Tag: "v1"}

	for range 20 {
		var g errgroup.Group

		for i := range 8 {
			g.Go(func() error {
				if i%2 == 0 {
					_ = d.Delete(t.Context(), tagDir.String())
					return nil
				}

				return d.PutContent(t.Context(), link.String(), []byte(img.ManifestDigest))
			})
		}

		if err := g.Wait(); err != nil {
			t.Fatalf("PutContent: %v", err)
		}

		refDir := filepath.Join(dir, "refs", name, "_tag", "v1")
		_, layoutErr := os.Stat(filepath.Join(refDir, "oci-layout"))
		_, indexErr := os.Stat(filepath.Join(refDir, "index.json"))

		if indexErr == nil && layoutErr != nil {
			t.Fatalf("index.json without oci-layout: %v", layoutErr)
		}
	}
}

func TestUploads(t *testing.T) {
	d, dir := newDriver(t)
	content := []byte("uploaded blob")
	dgst := digest.FromBytes(content)
	upload := registrypath.Path{Kind: registrypath.KindUpload, Name: name, UploadId: "id"}
	data := upload
	data.Rest = "data"

	w, err := d.Writer(t.Context(), data.String(), false)
	if err != nil {
		t.Fatalf("Writer: %v", err)
	}

	if _, err := w.Write(content); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := w.Commit(t.Context()); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	assertFile(t, dir, ".uploads/"+name+"/id/data", string(content))

	state := upload
	state.Rest = "hashstates/sha256/13"

	if err := d.PutContent(t.Context(), state.String(), []byte("state")); err != nil {
		t.Fatalf("PutContent hash state: %v", err)
	}

	states, err := d.List(t.Context(), path.Dir(state.String()))
	if err != nil || !slices.Equal(states, []string{state.String()}) {
		t.Errorf("List hash states = %v, %v, want [%s]", states, err, state)
	}

	if err := d.Move(t.Context(), data.String(), blobDataPath(dgst)); err != nil {
		t.Fatalf("Move: %v", err)
	}

	assertFile(t, dir, "blobs/sha256/"+dgst.Encoded(), string(content))

	if err := d.Delete(t.Context(), upload.String()); err != nil {
		t.Fatalf("Delete upload: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, ".uploads", name, "id")); !errors.Is(
		err, os.ErrNotExist,
	) {
		t.Errorf("upload directory after delete: %v, want not exist", err)
	}
}
