package flat_test

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

func TestBlobData(t *testing.T) { forEachStore(t, testBlobData) }

func testBlobData(t *testing.T, st store) {
	d := newDriverOn(t, st)
	content := []byte("blob content")
	dgst := digest.FromBytes(content)
	p := blobDataPath(dgst)

	putBlob(t, d, content)

	if got := readFile(t, st, "sha256_"+dgst.Encoded()); got != string(content) {
		t.Errorf("pool file = %q, want %q", got, content)
	}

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

	missing := blobDataPath(digest.FromString("missing"))
	if _, err := d.Stat(t.Context(), missing); !isBareNotFound(err) {
		t.Errorf("Stat of a missing blob: %v, want a bare PathNotFoundError", err)
	}

	if got := storeEntries(t, st); !slices.Equal(got, []string{"sha256_" + dgst.Encoded()}) {
		t.Errorf("store holds %v, want the blob only", got)
	}
}

func TestRefLinks(t *testing.T) { forEachStore(t, testRefLinks) }

func testRefLinks(t *testing.T, st store) {
	d := newDriverOn(t, st)
	img := registrytest.NewImage(t, "ref-links")
	dgst := digest.Digest(img.ManifestDigest)

	putBlob(t, d, img.Manifest)

	revision := revisionLink(name, dgst)
	tag := tagLink(name, "24.04")

	for _, p := range []registrypath.Path{revision, tag} {
		putLink(t, d, p, dgst)

		got, err := d.GetContent(t.Context(), p.String())
		if err != nil || string(got) != dgst.String() {
			t.Errorf("GetContent %s = %q, %v, want %q", p, got, err, dgst)
		}

		fi, err := d.Stat(t.Context(), p.String())
		if err != nil || fi.Size() != int64(len(dgst)) || fi.IsDir() {
			t.Errorf("Stat %s = %+v, %v", p, fi, err)
		}
	}

	want := "{\n  \"refs\": {\n" +
		refEntry(name+":24.04", dgst, len(img.Manifest), "24.04") + ",\n" +
		refEntry(name+"@"+dgst.String(), dgst, len(img.Manifest), "") + "\n  }\n}\n"
	if got := readFile(t, st, "refset.json"); got != want {
		t.Errorf("refset.json:\n%s\nwant\n%s", got, want)
	}

	// A new driver on the store reads the refs back.
	if got, err := newDriverOn(t, st).GetContent(t.Context(), tag.String()); err != nil ||
		string(got) != dgst.String() {
		t.Errorf("GetContent after restart = %q, %v", got, err)
	}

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

	if got := readFile(t, st, "refset.json"); got != "{\n  \"refs\": {}\n}\n" {
		t.Errorf("refset.json after delete = %q, want no refs", got)
	}

	for _, p := range []registrypath.Path{revision, tag} {
		if _, err := d.GetContent(t.Context(), p.String()); !isBareNotFound(err) {
			t.Errorf("GetContent %s after delete: %v, want a bare PathNotFoundError", p, err)
		}
	}

	if _, err := d.List(t.Context(), tagsDir); !isBareNotFound(err) {
		t.Errorf("List tags after delete: %v, want a bare PathNotFoundError", err)
	}
}

func TestRefLinkRejectsWrongContent(
	t *testing.T,
) {
	forEachStore(t, testRefLinkRejectsWrongContent)
}

func testRefLinkRejectsWrongContent(t *testing.T, st store) {
	d := newDriverOn(t, st)
	img := registrytest.NewImage(t, "wrong")

	putBlob(t, d, img.Manifest)

	other := digest.FromString("other")
	for _, tc := range []struct {
		p       registrypath.Path
		content string
	}{
		{revisionLink(name, other), img.ManifestDigest},
		{tagLink(name, "v1"), "not a digest"},
		{tagLink(name, "v1"), other.String()},
	} {
		err := d.PutContent(t.Context(), tc.p.String(), []byte(tc.content))
		if err == nil || isBareNotFound(err) {
			t.Errorf("PutContent %s %q: %v, want an error", tc.p, tc.content, err)
		}
	}
}

func TestTagHistoryIsDropped(t *testing.T) { forEachStore(t, testTagHistoryIsDropped) }

func testTagHistoryIsDropped(t *testing.T, st store) {
	d := newDriverOn(t, st)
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

	if err := d.Delete(t.Context(), index.String()); !isBareNotFound(err) {
		t.Errorf("Delete: %v, want a bare PathNotFoundError", err)
	}

	if got := storeEntries(t, st); len(got) != 0 {
		t.Errorf("store holds %v, want nothing", got)
	}
}

func TestUnknownPaths(t *testing.T) { forEachStore(t, testUnknownPaths) }

func testUnknownPaths(t *testing.T, st store) {
	d := newDriverOn(t, st)

	for _, p := range []string{"/elsewhere", registrypath.RepositoriesRoot + "/x/_other"} {
		if _, err := d.GetContent(t.Context(), p); !isBareNotFound(err) {
			t.Errorf("GetContent %s: %v, want a bare PathNotFoundError", p, err)
		}

		if err := d.PutContent(t.Context(), p, nil); err == nil || isBareNotFound(err) {
			t.Errorf("PutContent %s: %v, want an error", p, err)
		}

		if _, err := d.Writer(t.Context(), p, false); err == nil {
			t.Errorf("Writer %s: want an error", p)
		}
	}

	if u, err := d.RedirectURL(nil, blobDataPath(digest.FromString("x"))); u != "" || err != nil {
		t.Errorf("RedirectURL = %q, %v, want none", u, err)
	}

	if d.Name() != "flat" {
		t.Errorf("Name = %q, want flat", d.Name())
	}
}

// refEntry returns the indented refset.json entry of a ref to an image
// manifest.
func refEntry(key string, dgst digest.Digest, size int, tag string) string {
	desc := `            "mediaType": "application/vnd.oci.image.manifest.v1+json",
            "digest": "` + dgst.String() + `",
            "size": ` + strconv.Itoa(size)
	if tag != "" {
		desc += `,
            "annotations": {
              "org.opencontainers.image.ref.name": "` + tag + `"
            }`
	}

	return strings.Join([]string{
		`    "` + key + `": {`,
		`      "oci-layout": {`,
		`        "imageLayoutVersion": "1.0.0"`,
		`      },`,
		`      "index.json": {`,
		`        "schemaVersion": 2,`,
		`        "mediaType": "application/vnd.oci.image.index.v1+json",`,
		`        "manifests": [`,
		`          {`,
		desc,
		`          }`,
		`        ]`,
		`      }`,
		`    }`,
	}, "\n")
}
