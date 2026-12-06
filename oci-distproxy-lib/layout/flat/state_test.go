package flat_test

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/flat"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
)

func TestNewRefusesBrokenStore(t *testing.T) {
	dgst := digest.FromString("manifest")
	entry := func(version string) string {
		return `{"oci-layout":{"imageLayoutVersion":"` + version + `"},"index.json":{` +
			`"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
			`"digest":"` + dgst.String() + `","size":1}]}}`
	}

	for _, tc := range []struct {
		name    string
		refset  string
		mention []string
	}{
		{
			"unknown version",
			`{"refs":{"` + name + `:v1":` + entry("2.0.0") + `}}`,
			[]string{"refset.json", name + ":v1", "2.0.0"},
		},
		{"malformed", `{"refs":`, []string{"refset.json"}},
		{
			"bad key",
			`{"refs":{"` + name + `":` + entry("1.0.0") + `}}`,
			[]string{"refset.json", name},
		},
	} {
		forEachStore(t, func(t *testing.T, st store) {
			writeFile(t, st, "refset.json", tc.refset)

			_, _, err := flat.New(t.Context(), st.open(t))
			if err == nil {
				t.Fatal("New: want an error")
			}

			for _, want := range tc.mention {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("New: error %q does not name %s", err, want)
				}
			}
		})
	}
}

func TestUnknownKeyIsKept(t *testing.T) { forEachStore(t, testUnknownKeyIsKept) }

func testUnknownKeyIsKept(t *testing.T, st store) {
	writeFile(t, st, "refset.json", `{"refs":{},"future":{"a":1}}`)

	d, warnings, err := flat.New(t.Context(), st.open(t))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if len(warnings) != 1 || !errors.Is(warnings[0], ocidir.ErrUnknownKey) ||
		!strings.Contains(warnings[0].Error(), "future") {
		t.Fatalf("New: warnings %v, want one about future", warnings)
	}

	img := registrytest.NewImage(t, "unknown-key")
	putBlob(t, d, img.Manifest)
	putLink(t, d, tagLink(name, "v1"), digest.Digest(img.ManifestDigest))

	var set ocidir.RefSet
	if err := json.Unmarshal([]byte(readFile(t, st, "refset.json")), &set); err != nil {
		t.Fatalf("decode refset.json: %v", err)
	}

	if _, ok := set.Refs[name+":v1"]; !ok || fmt.Sprint(set.Unknown) != "map[future:map[a:1]]" {
		t.Errorf("refset.json after a push: %+v, want the ref and the unknown key", set)
	}
}

// TestWriteSkipsUnchangedSet checks that a change that leaves the set as it
// is does not rewrite refset.json.
func TestWriteSkipsUnchangedSet(t *testing.T) { forEachStore(t, testWriteSkipsUnchangedSet) }

func testWriteSkipsUnchangedSet(t *testing.T, st store) {
	inner := &failingWrites{StorageDriver: st.open(t)}
	d := mustNew(t, inner)
	img := registrytest.NewImage(t, "unchanged")
	dgst := digest.Digest(img.ManifestDigest)

	putBlob(t, d, img.Manifest)

	for range 3 {
		putLink(t, d, tagLink(name, "v1"), dgst)
		putLink(t, d, revisionLink(name, dgst), dgst)
	}

	if got := inner.count("PutContent /refset.json"); got != 2 {
		t.Errorf("refset.json written %d times, want 2", got)
	}
}

// TestFailedWriteKeepsState checks that a change whose write fails takes no
// effect, also not in memory.
func TestFailedWriteKeepsState(t *testing.T) { forEachStore(t, testFailedWriteKeepsState) }

func testFailedWriteKeepsState(t *testing.T, st store) {
	inner := &failingWrites{StorageDriver: st.open(t)}
	d := mustNew(t, inner)
	img := registrytest.NewImage(t, "failing")
	link := tagLink(name, "v1")

	putBlob(t, d, img.Manifest)
	inner.setFail(true)

	err := d.PutContent(t.Context(), link.String(), []byte(img.ManifestDigest))
	if !errors.Is(err, errWrite) || !strings.Contains(err.Error(), name+":v1") ||
		!strings.Contains(err.Error(), "refset.json") {
		t.Fatalf("PutContent: %v, want the write error naming the ref and refset.json", err)
	}

	if _, err := d.GetContent(t.Context(), link.String()); !isBareNotFound(err) {
		t.Errorf("GetContent after the failed write: %v, want a bare PathNotFoundError", err)
	}

	inner.setFail(false)
	putLink(t, d, link, digest.Digest(img.ManifestDigest))

	if got, err := d.GetContent(t.Context(), link.String()); err != nil ||
		string(got) != img.ManifestDigest {
		t.Errorf("GetContent after the retry = %q, %v", got, err)
	}
}

// TestReadOnlyInner checks that a store behind an inner driver that refuses
// every write serves its reads, and that every write reports the refusal.
func TestReadOnlyInner(t *testing.T) { forEachStore(t, testReadOnlyInner) }

func testReadOnlyInner(t *testing.T, st store) {
	img := registrytest.NewImage(t, "read-only")
	dgst := digest.Digest(img.ManifestDigest)

	referrer := digest.FromString("referrer")

	writer := newDriverOn(t, st)
	putBlob(t, writer, img.Manifest)
	putLink(t, writer, tagLink(name, "v1"), dgst)

	if err := registrylayout.New(writer).
		AddReferrer(t.Context(), name, dgst, referrer); err != nil {
		t.Fatalf("AddReferrer: %v", err)
	}

	inner := &failingWrites{StorageDriver: &noListing{StorageDriver: st.open(t)}}
	inner.setFail(true)
	d := mustNew(t, inner)

	if got, err := d.GetContent(t.Context(), tagLink(name, "v1").String()); err != nil ||
		string(got) != dgst.String() {
		t.Errorf("GetContent tag = %q, %v", got, err)
	}

	r, err := d.Reader(t.Context(), blobDataPath(dgst), 0)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	defer r.Close()

	if b, _ := io.ReadAll(r); string(b) != string(img.Manifest) {
		t.Errorf("Reader = %q, want the manifest", b)
	}

	tags := registrypath.Path{Kind: registrypath.KindTags, Name: name}.String()
	if got, err := d.List(t.Context(), tags); err != nil || len(got) != 1 {
		t.Errorf("List tags = %v, %v", got, err)
	}

	if got := walkManifests(t, d); len(got) != 1 {
		t.Errorf("catalog = %v, want %s only", got, name)
	}

	got, err := registrylayout.New(d).Referrers(t.Context(), name, dgst)
	if err != nil || len(got) != 1 || got[0] != referrer {
		t.Errorf("Referrers = %v, %v, want [%s]", got, err, referrer)
	}

	if n := inner.total(); n != 0 {
		t.Fatalf("construction and reads attempted %d writes, want none", n)
	}

	for _, write := range []func() error{
		func() error { return d.PutContent(t.Context(), tagLink(name, "v2").String(), []byte(dgst)) },
		func() error { return d.Delete(t.Context(), tagLink(name, "v1").String()) },
		func() error { return d.PutContent(t.Context(), blobDataPath(dgst), img.Manifest) },
		func() error { return d.Delete(t.Context(), blobDataPath(dgst)) },
	} {
		if err := write(); !errors.Is(err, errWrite) {
			t.Errorf("write: %v, want the refusal of the inner driver", err)
		}
	}

	if got, err := d.GetContent(t.Context(), tagLink(name, "v1").String()); err != nil ||
		string(got) != dgst.String() {
		t.Errorf("GetContent tag after the refused delete = %q, %v", got, err)
	}
}

func TestConcurrentRefWrites(t *testing.T) { forEachStore(t, testConcurrentRefWrites) }

func testConcurrentRefWrites(t *testing.T, st store) {
	d := newDriverOn(t, st)

	const n = 16

	images := make([]registrytest.Image, n)
	for i := range images {
		images[i] = registrytest.NewImage(t, fmt.Sprint("concurrent-", i))
		putBlob(t, d, images[i].Manifest)
	}

	var g errgroup.Group

	for i, img := range images {
		g.Go(func() error {
			return d.PutContent(
				t.Context(), tagLink(name, fmt.Sprint("t", i)).String(), []byte(img.ManifestDigest),
			)
		})
	}

	if err := g.Wait(); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	var set ocidir.RefSet
	if err := json.Unmarshal([]byte(readFile(t, st, "refset.json")), &set); err != nil {
		t.Fatalf("decode refset.json: %v", err)
	}

	if len(set.Refs) != n {
		t.Errorf("refset.json holds %d refs, want %d", len(set.Refs), n)
	}
}
