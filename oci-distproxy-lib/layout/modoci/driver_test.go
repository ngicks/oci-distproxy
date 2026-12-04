package modoci_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/modoci"
)

const (
	name      = "docker.io/library/ubuntu"
	otherName = "ghcr.io/owner/app"
)

func TestBlobData(t *testing.T) {
	d, dir := newDriver(t)
	content := []byte("blob content")
	dgst := digest.FromBytes(content)
	p := blobDataPath(dgst)

	if err := d.PutContent(t.Context(), p, content); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	assertFile(t, dir, "blobs/sha256/"+dgst.Encoded(), string(content))

	fi, err := d.Stat(t.Context(), p)
	if err != nil || fi.Size() != int64(len(content)) || fi.IsDir() || fi.Path() != p {
		t.Errorf("Stat = %+v, %v", fi, err)
	}

	r, err := d.Reader(t.Context(), p, 5)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	defer r.Close()

	if b, _ := io.ReadAll(r); string(b) != "content" {
		t.Errorf("Reader at 5 = %q, want %q", b, "content")
	}

	if _, err := d.Stat(t.Context(), blobDataPath(digest.FromString("missing"))); !isBareNotFound(
		err,
	) {
		t.Errorf("Stat of a missing blob: %v, want a bare PathNotFoundError", err)
	}
}

func TestRefLinks(t *testing.T) {
	d, dir := newDriver(t)
	img := registrytest.NewImage(t, "ref-links")
	dgst := digest.Digest(img.ManifestDigest)

	putBlob(t, d, img.Manifest)

	revision := registrypath.Path{Kind: registrypath.KindRevisionLink, Name: name, Digest: dgst}
	tag := registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: name, Tag: "24.04"}

	for _, p := range []registrypath.Path{revision, tag} {
		if err := d.PutContent(t.Context(), p.String(), []byte(dgst)); err != nil {
			t.Fatalf("PutContent %s: %v", p, err)
		}

		got, err := d.GetContent(t.Context(), p.String())
		if err != nil || string(got) != dgst.String() {
			t.Errorf("GetContent %s = %q, %v, want %q", p, got, err, dgst)
		}

		fi, err := d.Stat(t.Context(), p.String())
		if err != nil || fi.Size() != int64(len(dgst)) || fi.IsDir() {
			t.Errorf("Stat %s = %+v, %v", p, fi, err)
		}
	}

	refDir := "refs/" + name + "/_sha256/" + dgst.Encoded()
	tagDir := "refs/" + name + "/_tag/24.04"
	desc := `{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` +
		dgst.String() + `","size":` + strconv.Itoa(len(img.Manifest))

	assertFile(t, dir, refDir+"/oci-layout", `{"imageLayoutVersion":"1.0.0"}`)
	assertFile(t, dir, refDir+"/index.json", `{"schemaVersion":2,`+
		`"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[`+desc+`}]}`)
	assertFile(t, dir, tagDir+"/oci-layout", `{"imageLayoutVersion":"1.0.0"}`)
	assertFile(t, dir, tagDir+"/index.json", `{"schemaVersion":2,`+
		`"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[`+desc+
		`,"annotations":{"org.opencontainers.image.ref.name":"24.04"}}]}`)

	tagsDir := registrypath.Path{Kind: registrypath.KindTags, Name: name}.String()

	tags, err := d.List(t.Context(), tagsDir)
	if err != nil || !slices.Equal(tags, []string{tagsDir + "/24.04"}) {
		t.Errorf("List tags = %v, %v", tags, err)
	}

	// Untag deletes the tag directory and the manifest delete the revision
	// link.
	for _, p := range []string{tagsDir + "/24.04", revision.String()} {
		if err := d.Delete(t.Context(), p); err != nil {
			t.Fatalf("Delete %s: %v", p, err)
		}

		if err := d.Delete(t.Context(), p); !isBareNotFound(err) {
			t.Errorf("second Delete %s: %v, want a bare PathNotFoundError", p, err)
		}
	}

	for _, p := range []string{refDir, tagDir} {
		if _, err := os.Stat(filepath.Join(dir, p)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after delete: %v, want not exist", p, err)
		}
	}

	for _, p := range []registrypath.Path{revision, tag} {
		if _, err := d.GetContent(t.Context(), p.String()); !isBareNotFound(err) {
			t.Errorf("GetContent %s after delete: %v, want a bare PathNotFoundError", p, err)
		}
	}
}

// TestRefCommitPoint checks that a ref directory without index.json, as an
// interrupted write leaves it, is no ref.
func TestRefCommitPoint(t *testing.T) {
	d, dir := newDriver(t)

	writeFile(t, dir, "refs/"+name+"/_tag/half/oci-layout", `{"imageLayoutVersion":"1.0.0"}`)

	link := registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: name, Tag: "half"}
	if _, err := d.GetContent(t.Context(), link.String()); !isBareNotFound(err) {
		t.Errorf("GetContent: %v, want a bare PathNotFoundError", err)
	}

	tagsDir := registrypath.Path{Kind: registrypath.KindTags, Name: name}.String()
	if tags, err := d.List(t.Context(), tagsDir); err != nil || len(tags) != 0 {
		t.Errorf("List tags = %v, %v, want none", tags, err)
	}

	repo := registrypath.Path{Kind: registrypath.KindRepository, Name: name}.String()
	if entries, err := d.List(t.Context(), repo); err != nil || len(entries) != 0 {
		t.Errorf("List repository = %v, %v, want no _manifests", entries, err)
	}
}

// TestRefWithoutLayoutIsBroken checks that a ref whose index.json exists
// without its oci-layout fails, also for callers that unwrap errors.
func TestRefWithoutLayoutIsBroken(t *testing.T) {
	d, dir := newDriver(t)
	img := registrytest.NewImage(t, "broken")

	putBlob(t, d, img.Manifest)

	link := registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: name, Tag: "v1"}
	if err := d.PutContent(t.Context(), link.String(), []byte(img.ManifestDigest)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	if err := os.Remove(filepath.Join(dir, "refs", name, "_tag", "v1", "oci-layout")); err != nil {
		t.Fatalf("remove oci-layout: %v", err)
	}

	_, err := d.GetContent(t.Context(), link.String())
	if _, notFound := errors.AsType[storagedriver.PathNotFoundError](err); err == nil || notFound {
		t.Errorf("GetContent: %v, want an error that is no PathNotFoundError", err)
	}
}

func TestRefUnknownLayoutVersion(t *testing.T) {
	d, dir := newDriver(t)
	img := registrytest.NewImage(t, "unknown-version")

	putBlob(t, d, img.Manifest)

	link := registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: name, Tag: "v1"}
	if err := d.PutContent(t.Context(), link.String(), []byte(img.ManifestDigest)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	writeFile(t, dir, "refs/"+name+"/_tag/v1/oci-layout", `{"imageLayoutVersion":"2.0.0"}`)

	_, err := d.GetContent(t.Context(), link.String())
	if err == nil || !strings.Contains(err.Error(), name+":v1") ||
		!strings.Contains(err.Error(), "2.0.0") {
		t.Errorf("GetContent: error %v, want one naming %s:v1 and 2.0.0", err, name)
	}
}

func TestTagHistoryIsDropped(t *testing.T) {
	d, dir := newDriver(t)
	dgst := digest.FromString("manifest")
	index := registrypath.Path{
		Kind: registrypath.KindTagIndex, Name: name, Tag: "v1",
		Rest: "index/sha256/" + dgst.Encoded() + "/link",
	}

	if err := d.PutContent(t.Context(), index.String(), []byte(dgst)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	if _, err := d.GetContent(t.Context(), index.String()); !isBareNotFound(err) {
		t.Errorf("GetContent: %v, want a bare PathNotFoundError", err)
	}

	indexDir := registrypath.Path{
		Kind: registrypath.KindTagIndex, Name: name, Tag: "v1", Rest: "index",
	}
	if _, err := d.List(t.Context(), indexDir.String()); !isBareNotFound(err) {
		t.Errorf("List: %v, want a bare PathNotFoundError", err)
	}

	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("store holds %v, want nothing", entries)
	}
}

func TestUnknownPaths(t *testing.T) {
	d, _ := newDriver(t)

	for _, p := range []string{"/elsewhere", registrypath.RepositoriesRoot + "/x/_other"} {
		if _, err := d.GetContent(t.Context(), p); !isBareNotFound(err) {
			t.Errorf("GetContent %s: %v, want a bare PathNotFoundError", p, err)
		}

		if err := d.PutContent(t.Context(), p, nil); err == nil || isBareNotFound(err) {
			t.Errorf("PutContent %s: %v, want an error", p, err)
		}
	}
}

func TestRedirectURL(t *testing.T) {
	d, _ := newDriver(t)

	if u, err := d.RedirectURL(nil, blobDataPath(digest.FromString("x"))); u != "" || err != nil {
		t.Errorf("RedirectURL = %q, %v, want none", u, err)
	}
}

func newDriver(t *testing.T) (storagedriver.StorageDriver, string) {
	t.Helper()

	dir := t.TempDir()

	return newDriverOn(t, dir), dir
}

func newDriverOn(t *testing.T, dir string) storagedriver.StorageDriver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return modoci.New(vrootdriver.New(vroot.Widen(fsys)))
}

func putBlob(t *testing.T, d storagedriver.StorageDriver, content []byte) {
	t.Helper()

	if err := d.PutContent(
		t.Context(),
		blobDataPath(digest.FromBytes(content)),
		content,
	); err != nil {
		t.Fatalf("PutContent blob: %v", err)
	}
}

func blobDataPath(dgst digest.Digest) string {
	return registrypath.Path{Kind: registrypath.KindBlobData, Digest: dgst}.String()
}

func layerLink(repo string, dgst digest.Digest) string {
	return registrypath.Path{Kind: registrypath.KindLayerLink, Name: repo, Digest: dgst}.String()
}

func assertLayerLink(t *testing.T, d storagedriver.StorageDriver, link string, want digest.Digest) {
	t.Helper()

	got, err := d.GetContent(t.Context(), link)
	if err != nil || string(got) != want.String() {
		t.Errorf("GetContent %s = %q, %v, want %q", link, got, err, want)
	}
}

func assertFile(t *testing.T, dir, rel, want string) {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v, want %q", rel, got, err, want)
	}
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()

	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// isBareNotFound matches the way the registry tests for a missing path: a
// type switch without unwrapping.
func isBareNotFound(err error) bool {
	return reflect.TypeOf(err) == reflect.TypeFor[storagedriver.PathNotFoundError]()
}
