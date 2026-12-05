package server_test

import (
	json "encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

func newFlatConfig(t *testing.T, dir string, writeOnce bool) server.Config {
	t.Helper()

	return newExportConfig(t, dir, exportlayout.Flat, writeOnce)
}

func TestFlatGolden(t *testing.T) {
	forEachKind(t, []storeKind{dirKind, s3Kind}, testFlatGolden)
}

func testFlatGolden(t *testing.T, st testStore) {
	baseUrl := startServerWith(t, newExportConfigOn(t, st.inner(t), exportlayout.Flat, false))
	g := pushGolden(t, baseUrl)

	wantFiles := []string{"refset.json"}
	addBlob := func(b []byte) {
		wantFiles = append(wantFiles, "sha256_"+encoded(registrytest.Digest(b)))
	}

	refs := map[string]string{
		ubuntu + ":24.04": flatEntry(registrytest.MediaTypeImageIndex, g.index.Manifest, "24.04"),
	}
	addRef := func(mediaType string, manifest []byte) {
		addBlob(manifest)
		refs[ubuntu+"@"+registrytest.Digest(manifest)] = flatEntry(mediaType, manifest, "")
	}

	for _, img := range g.index.Images {
		addBlob(img.Config)
		addBlob(img.Layer)
		addRef(registrytest.MediaTypeImageManifest, img.Manifest)
	}

	addRef(registrytest.MediaTypeImageIndex, g.index.Manifest)
	addBlob(g.sbom.Config)
	addBlob(g.sbom.Layer)
	addRef(registrytest.MediaTypeImageManifest, g.sbom.Manifest)

	files := st.files(t)
	assertBucketHoldsOnlyStore(t, st)

	// The platform images share their layer.
	slices.Sort(wantFiles)
	wantFiles = slices.Compact(wantFiles)

	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, wantFiles) {
		t.Errorf("store files:\n%v\nwant\n%v", got, wantFiles)
	}

	var entries []string
	for _, key := range slices.Sorted(maps.Keys(refs)) {
		entries = append(entries, `    "`+key+`": `+refs[key])
	}

	want := "{\n  \"refs\": {\n" + strings.Join(entries, ",\n") + "\n  },\n" +
		"  \"referrers\": {\n    \"" + ubuntu + "\": {\n      \"" + g.index.ManifestDigest +
		"\": [\n        \"" + g.sbom.ManifestDigest + "\"\n      ]\n    }\n  }\n}\n"

	if got := string(files["refset.json"]); got != want {
		t.Errorf("refset.json:\n%s\nwant\n%s", got, want)
	}
}

// flatEntry returns the indented refset.json value of a ref to manifest.
func flatEntry(mediaType string, manifest []byte, tag string) string {
	desc := `            "mediaType": "` + mediaType + `",
            "digest": "` + registrytest.Digest(manifest) + `",
            "size": ` + strconv.Itoa(len(manifest))
	if tag != "" {
		desc += `,
            "annotations": {
              "` + refNameKey + `": "` + tag + `"
            }`
	}

	return `{
      "oci-layout": {
        "imageLayoutVersion": "1.0.0"
      },
      "index.json": {
        "schemaVersion": 2,
        "mediaType": "` + registrytest.MediaTypeImageIndex + `",
        "manifests": [
          {
` + desc + `
          }
        ]
      }
    }`
}

func TestFlatReferrersKey(t *testing.T) {
	dir := t.TempDir()
	baseUrl := startServerWith(t, newFlatConfig(t, dir, false))

	idx := registrytest.NewIndex(t, "golden", "amd64", "arm64")
	registrytest.PushIndex(t, baseUrl, ubuntu, "24.04", idx)

	if got := getReferrers(t, baseUrl, ubuntu, idx.ManifestDigest); len(got) != 0 {
		t.Errorf("referrers before the artifact push: %+v, want none", got)
	}

	if _, ok := readRefSet(t, dir).Referrers[ubuntu]; ok {
		t.Errorf("refset.json has referrers of %s before the artifact push", ubuntu)
	}

	g := pushGolden(t, baseUrl)
	assertReferrer(t, baseUrl, g)

	second := registrytest.NewArtifactFor(
		t, "second-sbom", sbomType, registrytest.MediaTypeImageIndex, g.index.Manifest,
	)
	pushArtifact(t, baseUrl, ubuntu, second)

	if got := getReferrers(t, baseUrl, ubuntu, g.index.ManifestDigest); len(got) != 2 {
		t.Errorf("referrers after the second artifact push: %+v, want two", got)
	}

	for _, tc := range []struct {
		deleted string
		want    []string
	}{
		{g.sbom.ManifestDigest, []string{second.ManifestDigest}},
		{second.ManifestDigest, nil},
	} {
		resp, body := registrytest.DeleteManifest(t, baseUrl, ubuntu, tc.deleted)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("DELETE %s: status %d, body %s", tc.deleted, resp.StatusCode, body)
		}

		set := readRefSet(t, dir)
		if got := set.Referrers[ubuntu][digest.Digest(g.index.ManifestDigest)]; !slices.Equal(
			stringsOf(got), tc.want,
		) {
			t.Errorf("referrers after deleting %s = %v, want %v", tc.deleted, got, tc.want)
		}
	}

	if b, _ := os.ReadFile(filepath.Join(dir, "refset.json")); strings.Contains(
		string(b), `"referrers"`,
	) {
		t.Errorf("refset.json keeps an empty referrers key:\n%s", b)
	}
}

func TestFlatRefusesUnknownVersion(t *testing.T) {
	dir := t.TempDir()
	img := registrytest.NewImage(t, "unknown-version")

	baseUrl, stop := startStoppable(t, newFlatConfig(t, dir, false))
	registrytest.Push(t, baseUrl, ubuntu, "v1", img)
	stop()

	p := filepath.Join(dir, "refset.json")

	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read refset.json: %v", err)
	}

	b = []byte(strings.Replace(string(b), `"1.0.0"`, `"2.0.0"`, 1))
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatalf("write refset.json: %v", err)
	}

	_, _, err = exportlayout.New(t.Context(), newDriver(t, dir), exportlayout.Flat)
	if err == nil || !strings.Contains(err.Error(), ubuntu+":v1") ||
		!strings.Contains(err.Error(), "2.0.0") {
		t.Errorf("exportlayout.New: %v, want an error naming %s:v1 and 2.0.0", err, ubuntu)
	}
}

func TestFlatKeepsUnknownKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "refset.json")

	if err := os.WriteFile(p, []byte(`{"refs":{},"future":["kept"]}`), 0o644); err != nil {
		t.Fatalf("write refset.json: %v", err)
	}

	exp, warnings, err := exportlayout.New(t.Context(), newDriver(t, dir), exportlayout.Flat)
	if err != nil {
		t.Fatalf("exportlayout.New: %v", err)
	}

	if len(warnings) != 1 || !strings.Contains(warnings[0].Error(), "future") {
		t.Errorf("exportlayout.New: warnings %v, want one naming future", warnings)
	}

	store := registrylayout.New(exp)
	baseUrl := startServerWith(t, server.Config{
		Driver: exp, Index: store, Manifests: store, Tags: store, WriteOnce: true,
	})
	registrytest.Push(t, baseUrl, ubuntu, "v1", registrytest.NewImage(t, "unknown-key"))

	set := readRefSet(t, dir)
	if _, ok := set.Refs[ubuntu+":v1"]; !ok || fmt.Sprint(set.Unknown) != "map[future:[kept]]" {
		t.Errorf(
			"refset.json after a push: refs %v, unknown %v",
			slices.Collect(maps.Keys(set.Refs)),
			set.Unknown,
		)
	}
}

func TestFlatConcurrentPush(t *testing.T) {
	dir := t.TempDir()
	baseUrl := startServerWith(t, newFlatConfig(t, dir, true))

	const n = 8

	images := make([]registrytest.Image, n)
	for i := range images {
		images[i] = registrytest.NewImage(t, fmt.Sprint("concurrent-", i))
		registrytest.PushBlob(t, baseUrl, ubuntu, images[i].Config)
		registrytest.PushBlob(t, baseUrl, ubuntu, images[i].Layer)
	}

	// Only the manifest pushes change refset.json, so they run at once. The
	// registrytest helpers stop the test on failure, which only the test
	// goroutine may do.
	var g errgroup.Group

	for i, img := range images {
		g.Go(func() error {
			res, err := putManifestConcurrently(
				t,
				baseUrl,
				ubuntu,
				fmt.Sprint("t", i),
				img.Manifest,
			)
			if err != nil {
				return err
			}

			if res.status != http.StatusCreated {
				return fmt.Errorf("PUT t%d: status %d, body %s", i, res.status, res.body)
			}

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}

	set := readRefSet(t, dir)
	for i := range n {
		if _, ok := set.Refs[fmt.Sprint(ubuntu, ":t", i)]; !ok {
			t.Errorf("refset.json lacks %s:t%d", ubuntu, i)
		}
	}

	// Each image adds its tag and its digest ref.
	if len(set.Refs) != 2*n {
		t.Errorf("refset.json holds %d refs, want %d", len(set.Refs), 2*n)
	}
}

func readRefSet(t *testing.T, dir string) ocidir.RefSet {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(dir, "refset.json"))
	if err != nil {
		t.Fatalf("read refset.json: %v", err)
	}

	var set ocidir.RefSet
	if err := json.Unmarshal(b, &set); err != nil {
		t.Fatalf("decode refset.json: %v", err)
	}

	return set
}

func stringsOf[S ~string](in []S) []string {
	var out []string
	for _, s := range in {
		out = append(out, string(s))
	}

	return out
}
