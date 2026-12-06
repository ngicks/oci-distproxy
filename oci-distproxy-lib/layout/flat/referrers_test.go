package flat_test

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
)

// TestReferrersThroughStore runs the referrers index of registrylayout.Store
// on the driver, which is how the server composes them.
func TestReferrersThroughStore(t *testing.T) { forEachStore(t, testReferrersThroughStore) }

func testReferrersThroughStore(t *testing.T, st store) {
	d := newDriverOn(t, st)
	store := registrylayout.New(d)

	subject := digest.FromString("subject")
	sha256Ref := digest.FromString("referrer")
	sha512Ref := digest.SHA512.FromString("referrer")

	for _, r := range []digest.Digest{sha512Ref, sha256Ref, sha256Ref} {
		if err := store.AddReferrer(t.Context(), name, subject, r); err != nil {
			t.Fatalf("AddReferrer %s: %v", r, err)
		}
	}

	want := `  "referrers": {
    "` + name + `": {
      "` + subject.String() + `": [
        "` + sha256Ref.String() + `",
        "` + sha512Ref.String() + `"
      ]
    }
  }
}
`
	if got := readFile(t, st, "refset.json"); !strings.HasSuffix(got, want) {
		t.Errorf("refset.json:\n%s\nwant it to end with\n%s", got, want)
	}

	assertReferrers(t, store, name, subject, sha256Ref, sha512Ref)
	assertReferrers(t, store, otherName, subject)
	assertReferrers(t, registrylayout.New(newDriverOn(t, st)), name, subject, sha256Ref, sha512Ref)

	for _, r := range []digest.Digest{sha512Ref, sha512Ref} {
		if err := store.RemoveReferrer(t.Context(), name, subject, r); err != nil {
			t.Fatalf("RemoveReferrer: %v", err)
		}
	}

	assertReferrers(t, store, name, subject, sha256Ref)

	if err := store.RemoveReferrer(t.Context(), name, subject, sha256Ref); err != nil {
		t.Fatalf("RemoveReferrer: %v", err)
	}

	assertReferrers(t, store, name, subject)

	if got := readFile(t, st, "refset.json"); got != "{\n  \"refs\": {}\n}\n" {
		t.Errorf("refset.json after the last remove = %q, want no referrers key", got)
	}
}

func assertReferrers(
	t *testing.T,
	store *registrylayout.Store,
	repo string,
	subject digest.Digest,
	want ...digest.Digest,
) {
	t.Helper()

	got, err := store.Referrers(t.Context(), repo, subject)
	if err != nil {
		t.Fatalf("Referrers: %v", err)
	}

	slices.Sort(got)

	if !slices.Equal(got, want) {
		t.Errorf("Referrers of %s@%s = %v, want %v", repo, subject, got, want)
	}
}

func TestLayerLinkDeleteMarks(t *testing.T) { forEachStore(t, testLayerLinkDeleteMarks) }

func testLayerLinkDeleteMarks(t *testing.T, st store) {
	d := newDriverOn(t, st)
	content := []byte("layer")
	dgst := digest.FromBytes(content)

	putBlob(t, d, content)

	linkA := layerLink(name, dgst)
	linkB := layerLink(otherName, dgst)

	if err := d.Delete(t.Context(), linkA); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	for _, p := range []string{linkA, path.Dir(linkA)} {
		if _, err := d.Stat(t.Context(), p); !isBareNotFound(err) {
			t.Errorf("Stat %s after delete: %v, want a bare PathNotFoundError", p, err)
		}
	}

	if got, err := d.GetContent(t.Context(), linkB); err != nil || string(got) != dgst.String() {
		t.Errorf("GetContent %s = %q, %v", linkB, got, err)
	}

	if got := readFile(t, st, "sha256_"+dgst.Encoded()); got != string(content) {
		t.Errorf("pool file after delete = %q", got)
	}

	if err := d.PutContent(t.Context(), linkA, []byte(dgst)); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	if got, err := d.GetContent(t.Context(), linkA); err != nil || string(got) != dgst.String() {
		t.Errorf("GetContent %s after the upload = %q, %v", linkA, got, err)
	}
}

func TestUploads(t *testing.T) { forEachStore(t, testUploads) }

func testUploads(t *testing.T, st store) {
	d := newDriverOn(t, st)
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

	if got := readFile(t, st, ".uploads/"+name+"/id/data"); got != string(content) {
		t.Errorf("upload data = %q", got)
	}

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

	if got := readFile(t, st, "sha256_"+dgst.Encoded()); got != string(content) {
		t.Errorf("pool file = %q", got)
	}

	if err := d.Delete(t.Context(), upload.String()); err != nil {
		t.Fatalf("Delete upload: %v", err)
	}

	if exists(t, st, ".uploads/"+name+"/id") {
		t.Error("upload directory exists after delete")
	}
}
