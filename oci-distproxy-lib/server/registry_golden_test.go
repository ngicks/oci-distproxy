package server_test

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestRegistryGoldenKeys pushes the golden images into the registry layout
// in a directory and in a bucket. The bucket holds below s3Prefix exactly
// the files of the directory, with the same content.
func TestRegistryGoldenKeys(t *testing.T) {
	push := func(t *testing.T, st testStore) (goldenPush, map[string][]byte) {
		t.Helper()

		baseUrl := startServerWith(t, newConfigOn(st.inner(t)))
		g := pushGolden(t, baseUrl)

		return g, st.files(t)
	}

	g, want := push(t, newDirStore(t))

	referrer := slashPath(
		"docker/registry/v2/repositories", ubuntu,
		"_referrers/sha256", encoded(g.index.ManifestDigest),
		"sha256", encoded(g.sbom.ManifestDigest), "link",
	)
	if string(want[referrer]) != g.sbom.ManifestDigest {
		t.Errorf("directory: referrer link %s = %q, want %s",
			referrer, want[referrer], g.sbom.ManifestDigest)
	}

	for p := range want {
		if !strings.HasPrefix(p, "docker/registry/v2/") {
			t.Errorf("directory: file %s outside docker/registry/v2/", p)
		}
	}

	t.Run("s3", func(t *testing.T) {
		st := newS3Store(t)
		_, got := push(t, st)

		assertBucketHoldsOnlyStore(t, st)

		gotKeys := slices.Sorted(maps.Keys(got))
		if wantKeys := slices.Sorted(maps.Keys(want)); !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("bucket files:\n%v\nwant the directory files\n%v", gotKeys, wantKeys)
		}

		for p, content := range want {
			if !bytes.Equal(got[p], content) {
				t.Errorf("%s = %q, want %q", p, got[p], content)
			}
		}
	})
}
