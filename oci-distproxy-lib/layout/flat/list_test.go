package flat_test

import (
	"errors"
	"slices"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

// TestCatalogWalk walks the repositories root as the catalog of the registry
// does, without a listing of the inner driver.
func TestCatalogWalk(t *testing.T) { forEachStore(t, testCatalogWalk) }

func testCatalogWalk(t *testing.T, st store) {
	d := newDriverOn(t, st)

	if got := walkManifests(t, d); len(got) != 0 {
		t.Errorf("catalog of an empty store = %v, want none", got)
	}

	img := registrytest.NewImage(t, "catalog")
	dgst := digest.Digest(img.ManifestDigest)
	nested := name + "/nested"

	putBlob(t, d, img.Manifest)
	putLink(t, d, tagLink(name, "v1"), dgst)
	putLink(t, d, tagLink(nested, "v1"), dgst)
	putLink(t, d, revisionLink(otherName, dgst), dgst)

	want := []string{
		rp.Path{Kind: rp.KindManifests, Name: name}.String(),
		rp.Path{Kind: rp.KindManifests, Name: nested}.String(),
		rp.Path{Kind: rp.KindManifests, Name: otherName}.String(),
	}
	if got := walkManifests(t, d); !slices.Equal(got, want) {
		t.Errorf("catalog = %v, want %v", got, want)
	}

	repo := rp.Path{Kind: rp.KindRepository, Name: name}.String()

	got, err := d.List(t.Context(), repo)
	if err != nil || !slices.Equal(got, []string{
		rp.Path{Kind: rp.KindRepository, Name: nested}.String(),
		rp.Path{Kind: rp.KindManifests, Name: name}.String(),
	}) {
		t.Errorf("List %s = %v, %v", repo, got, err)
	}

	for _, tc := range []struct {
		p    rp.Path
		want []rp.Path
	}{
		{
			rp.Path{Kind: rp.KindManifests, Name: otherName},
			[]rp.Path{{Kind: rp.KindRevisions, Name: otherName}},
		},
		{
			rp.Path{Kind: rp.KindRevisions, Name: otherName},
			[]rp.Path{{Kind: rp.KindRevisionAlg, Name: otherName, Alg: digest.SHA256}},
		},
		{
			rp.Path{Kind: rp.KindRevisionAlg, Name: otherName, Alg: digest.SHA256},
			[]rp.Path{{Kind: rp.KindRevisionDir, Name: otherName, Digest: dgst}},
		},
		{
			rp.Path{Kind: rp.KindTagDir, Name: name, Tag: "v1"},
			[]rp.Path{{Kind: rp.KindTagCurrentDir, Name: name, Tag: "v1"}},
		},
	} {
		var want []string
		for _, w := range tc.want {
			want = append(want, w.String())
		}

		if got, err := d.List(t.Context(), tc.p.String()); err != nil || !slices.Equal(got, want) {
			t.Errorf("List %s = %v, %v, want %v", tc.p, got, err, want)
		}
	}

	for _, p := range []rp.Path{
		{Kind: rp.KindTags, Name: otherName},
		{Kind: rp.KindRevisions, Name: name + "/missing"},
		{Kind: rp.KindRepository, Name: "docker.io/library/missing"},
	} {
		if _, err := d.List(t.Context(), p.String()); !isBareNotFound(err) {
			t.Errorf("List %s: %v, want a bare PathNotFoundError", p, err)
		}

		if _, err := d.Stat(t.Context(), p.String()); !isBareNotFound(err) {
			t.Errorf("Stat %s: %v, want a bare PathNotFoundError", p, err)
		}
	}

	if err := d.Delete(t.Context(), repo); err != nil {
		t.Fatalf("Delete %s: %v", repo, err)
	}

	want = []string{rp.Path{Kind: rp.KindManifests, Name: otherName}.String()}
	if got := walkManifests(t, d); !slices.Equal(got, want) {
		t.Errorf("catalog after deleting %s = %v, want %v", name, got, want)
	}

	if err := d.Delete(t.Context(), repo); !isBareNotFound(err) {
		t.Errorf("second Delete %s: %v, want a bare PathNotFoundError", repo, err)
	}
}

// TestPoolIsNotListed checks that the directories only the garbage collector
// lists are refused instead of answered with a listing of the store root.
func TestPoolIsNotListed(t *testing.T) { forEachStore(t, testPoolIsNotListed) }

func testPoolIsNotListed(t *testing.T, st store) {
	d := newDriverOn(t, st)

	for _, p := range []rp.Path{
		{Kind: rp.KindBlobs},
		{Kind: rp.KindBlobAlg, Alg: digest.SHA256},
		{Kind: rp.KindLayers, Name: name},
	} {
		if _, err := d.List(t.Context(), p.String()); err == nil || isBareNotFound(err) {
			t.Errorf("List %s: %v, want an error", p, err)
		}
	}
}

// walkManifests returns the _manifests directories a walk of the
// repositories root reaches, which is what the catalog reports.
func walkManifests(t *testing.T, d storagedriver.StorageDriver) []string {
	t.Helper()

	var out []string

	err := d.Walk(t.Context(), rp.RepositoriesRoot, func(fi storagedriver.FileInfo) error {
		if rp.Parse(fi.Path()).Kind == rp.KindManifests {
			out = append(out, fi.Path())
			return storagedriver.ErrSkipDir
		}

		return nil
	})
	if err != nil && !errors.Is(err, storagedriver.ErrSkipDir) {
		t.Fatalf("Walk: %v", err)
	}

	return out
}
