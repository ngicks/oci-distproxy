package server_test

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

func TestModociGolden(t *testing.T) {
	forEachKind(t, []storeKind{dirKind, s3Kind}, testModociGolden)
}

func testModociGolden(t *testing.T, st testStore) {
	baseUrl := startServerWith(
		t, newExportConfigOn(t, st.inner(t), exportlayout.ModifiedOci, false),
	)
	g := pushGolden(t, baseUrl)

	want := map[string]string{}
	refs := "refs/" + ubuntu

	addBlob := func(b []byte) { want["blobs/sha256/"+encoded(registrytest.Digest(b))] = string(b) }
	addRef := func(dir, mediaType string, manifest []byte, tag string) {
		want[dir+"/oci-layout"] = ociLayoutV1
		want[dir+"/index.json"] = refIndex(mediaType, manifest, tag)
	}

	for _, img := range g.index.Images {
		addBlob(img.Config)
		addBlob(img.Layer)
		addBlob(img.Manifest)
		addRef(
			refs+"/_sha256/"+encoded(img.ManifestDigest),
			registrytest.MediaTypeImageManifest, img.Manifest, "",
		)
	}

	addBlob(g.index.Manifest)
	addRef(
		refs+"/_sha256/"+encoded(g.index.ManifestDigest),
		registrytest.MediaTypeImageIndex, g.index.Manifest, "",
	)
	addRef(refs+"/_tag/24.04", registrytest.MediaTypeImageIndex, g.index.Manifest, "24.04")

	addBlob(g.sbom.Config)
	addBlob(g.sbom.Layer)
	addBlob(g.sbom.Manifest)
	addRef(
		refs+"/_sha256/"+encoded(g.sbom.ManifestDigest),
		registrytest.MediaTypeImageManifest, g.sbom.Manifest, "",
	)
	want[refs+"/_referrers/"+encoded(g.index.ManifestDigest)+"/"+encoded(g.sbom.ManifestDigest)] =
		g.sbom.ManifestDigest

	got := st.files(t)
	assertBucketHoldsOnlyStore(t, st)

	for _, p := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[p]; !ok {
			t.Errorf("unexpected file %s", p)
		}
	}

	for _, p := range slices.Sorted(maps.Keys(want)) {
		content, ok := got[p]
		switch {
		case !ok:
			t.Errorf("missing file %s", p)
		case filepath.Base(p) == "index.json":
			assertSameJson(t, p, content, want[p])
		case string(content) != want[p]:
			t.Errorf("%s = %q, want %q", p, content, want[p])
		}
	}
}

// TestModociSkopeoReadsRefs checks that skopeo reads a ref directory of the
// store as an OCI image layout with the shared blob directory.
func TestModociSkopeoReadsRefs(t *testing.T) {
	skopeo, err := exec.LookPath("skopeo")
	if err != nil {
		t.Skip("skopeo is not on PATH; the modified-oci layout is not checked against it")
	}

	dir := t.TempDir()
	baseUrl := startServerWith(t, newModociConfig(t, dir, false))
	g := pushGolden(t, baseUrl)

	amd64 := g.index.Images[0]
	refs := filepath.Join(dir, "refs", filepath.FromSlash(ubuntu))

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"tag", filepath.Join(refs, "_tag", "24.04")},
		{"digest", filepath.Join(refs, "_sha256", encoded(amd64.ManifestDigest))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")

			// The platform override keeps the choice among the index
			// entries independent of the host.
			cmd := exec.CommandContext(t.Context(), skopeo,
				"--insecure-policy", "--override-os", "linux", "--override-arch", "amd64",
				"copy", "--src-shared-blob-dir", filepath.Join(dir, "blobs"),
				"oci:"+tc.dir, "dir:"+out,
			)
			cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir())

			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("skopeo copy: %v\n%s", err, b)
			}

			manifest, err := os.ReadFile(filepath.Join(out, "manifest.json"))
			if err != nil {
				t.Fatalf("copied manifest: %v", err)
			}

			if !bytes.Equal(manifest, amd64.Manifest) {
				t.Errorf("copied manifest %s, want the amd64 manifest %s", manifest, amd64.Manifest)
			}

			layer, err := os.ReadFile(filepath.Join(out, encoded(registrytest.Digest(amd64.Layer))))
			if err != nil || !bytes.Equal(layer, amd64.Layer) {
				t.Errorf("copied layer %q, %v, want %q", layer, err, amd64.Layer)
			}
		})
	}
}
