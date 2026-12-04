package ocidir_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

const ubuntu = "docker.io/library/ubuntu"

var (
	indexDigest = digest.FromString("index")
	sbomA       = digest.FromString("sbom a")
	sbomB       = digest.FromString("sbom b")
)

func sampleSet() ocidir.RefSet {
	desc := ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageIndex,
		Digest:    indexDigest,
		Size:      1234,
	}
	tagged := desc
	tagged.Annotations = map[string]string{ocispec.AnnotationRefName: "24.04"}

	return ocidir.RefSet{
		Refs: map[string]ocidir.RefSetEntry{
			ubuntu + "@" + indexDigest.String(): {Dir: ocidir.NewV1(desc)},
			ubuntu + ":24.04":                   {Dir: ocidir.NewV1(tagged)},
		},
		Referrers: map[string]map[digest.Digest][]digest.Digest{
			ubuntu:          {indexDigest: {sbomB, sbomA, sbomB}, sbomA: {}},
			"ghcr.io/empty": {},
		},
	}
}

func sampleGolden() string {
	entry := func(annotations string) string {
		return `{"oci-layout":{"imageLayoutVersion":"1.0.0"},"index.json":{"schemaVersion":2,` +
			`"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{` +
			`"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` +
			indexDigest.String() + `","size":1234` + annotations + `}]}}`
	}

	return `{"refs":{` +
		`"` + ubuntu + `:24.04":` +
		entry(`,"annotations":{"org.opencontainers.image.ref.name":"24.04"}`) +
		`,"` + ubuntu + `@` + indexDigest.String() + `":` + entry("") +
		`},"referrers":{"` + ubuntu + `":{"` + indexDigest.String() + `":["` +
		sbomA.String() + `","` + sbomB.String() + `"]}}}`
}

func TestRefSetGolden(t *testing.T) {
	for range 5 {
		got, err := json.Marshal(sampleSet())
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}

		if want := sampleGolden(); string(got) != want {
			t.Fatalf("Marshal:\ngot  %s\nwant %s", got, want)
		}
	}

	// The canonical form does not depend on the options of the caller.
	got, err := json.Marshal(sampleSet(), json.Deterministic(false))
	if err != nil || string(got) != sampleGolden() {
		t.Errorf("Marshal without Deterministic = %s, %v", got, err)
	}
}

func TestRefSetRoundTrip(t *testing.T) {
	b, err := json.Marshal(sampleSet(), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var got ocidir.RefSet
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	want := sampleSet()
	want.Referrers = map[string]map[digest.Digest][]digest.Digest{
		ubuntu: {indexDigest: {sbomA, sbomB}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip:\ngot  %+v\nwant %+v", got, want)
	}

	if w := got.Validate(); len(w) != 0 {
		t.Errorf("Validate = %v, want no warnings", w)
	}
}

func TestRefSetEmpty(t *testing.T) {
	got, err := json.Marshal(ocidir.RefSet{})
	if err != nil || string(got) != `{"refs":{}}` {
		t.Errorf("Marshal(empty) = %s, %v", got, err)
	}

	var s ocidir.RefSet
	if err := json.Unmarshal([]byte(`{}`), &s); err != nil || len(s.Refs) != 0 {
		t.Errorf("Unmarshal({}) = %+v, %v", s, err)
	}
}

func TestRefSetUnknownKey(t *testing.T) {
	raw := `{"refs":{},"zeta":{"b":1,"a":[true]},"big":12345678901234567890}`

	var s ocidir.RefSet
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	warnings := s.Validate()
	if len(warnings) != 2 {
		t.Fatalf("Validate = %v, want two warnings", warnings)
	}

	for i, key := range []string{"big", "zeta"} {
		if !errors.Is(warnings[i], ocidir.ErrUnknownKey) ||
			!strings.Contains(warnings[i].Error(), key) {
			t.Errorf("warning %d = %v, want ErrUnknownKey naming %s", i, warnings[i], key)
		}
	}

	got, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	// The keys survive a rewrite. The number passes through float64.
	want := `{"refs":{},"big":12345678901234567000,"zeta":{"a":[true],"b":1}}`
	if string(got) != want {
		t.Errorf("Marshal = %s, want %s", got, want)
	}
}

func TestRefSetDecodeErrors(t *testing.T) {
	entry := func(version string, dgst digest.Digest) string {
		return `{"oci-layout":{"imageLayoutVersion":"` + version + `"},"index.json":{` +
			`"schemaVersion":2,"manifests":[{"mediaType":"` + ocispec.MediaTypeImageManifest +
			`","digest":"` + dgst.String() + `","size":1}]}}`
	}

	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{
			"unknown version",
			`{"refs":{"` + ubuntu + `:v1":` + entry("2.0.0", indexDigest) + `}}`,
			[]string{ubuntu + ":v1", "2.0.0"},
		},
		{
			"missing version",
			`{"refs":{"` + ubuntu + `:v1":{"index.json":{}}}}`,
			[]string{ubuntu + ":v1", "imageLayoutVersion"},
		},
		{
			"bad key",
			`{"refs":{"` + ubuntu + `":` + entry("1.0.0", indexDigest) + `}}`,
			[]string{ubuntu},
		},
		{
			"digest mismatch",
			`{"refs":{"` + ubuntu + `@` + sbomA.String() + `":` + entry("1.0.0", indexDigest) + `}}`,
			[]string{ubuntu + "@" + sbomA.String(), indexDigest.String()},
		},
		{
			"bad descriptor digest",
			`{"refs":{"` + ubuntu + `:v1":` + entry("1.0.0", "sha256:short") + `}}`,
			[]string{ubuntu + ":v1", "sha256:short"},
		},
		{
			"two descriptors",
			`{"refs":{"` + ubuntu + `:v1":{"oci-layout":{"imageLayoutVersion":"1.0.0"},` +
				`"index.json":{"manifests":[{},{}]}}}}`,
			[]string{ubuntu + ":v1", "2 entries"},
		},
		{
			"bad referrer",
			`{"refs":{},"referrers":{"` + ubuntu + `":{"` + indexDigest.String() + `":["x"]}}}`,
			[]string{ubuntu, `"x"`},
		},
		{
			"bad subject",
			`{"refs":{},"referrers":{"` + ubuntu + `":{"x":[]}}}`,
			[]string{ubuntu, `"x"`},
		},
		{
			"bad repository",
			`{"refs":{},"referrers":{"Ubuntu":{}}}`,
			[]string{"Ubuntu"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s ocidir.RefSet

			err := json.Unmarshal([]byte(tc.raw), &s)
			if err == nil {
				t.Fatal("Unmarshal: want an error")
			}

			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %s", err, want)
				}
			}
		})
	}
}

func TestRefSetEntryWithoutDir(t *testing.T) {
	s := ocidir.RefSet{Refs: map[string]ocidir.RefSetEntry{ubuntu + ":v1": {}}}
	if _, err := json.Marshal(s); err == nil {
		t.Error("Marshal of an entry without Dir: want an error")
	}
}

// TestRefSetEntryDeterministic checks that an entry encodes to the same
// bytes every time, also with maps of several keys, even when marshaled on
// its own.
func TestRefSetEntryDeterministic(t *testing.T) {
	annotations := map[string]string{}
	for i := range 16 {
		annotations[string(rune('a'+i))] = "v"
	}

	entry := ocidir.RefSetEntry{Dir: ocidir.NewV1(ocispec.Descriptor{
		MediaType:   ocispec.MediaTypeImageManifest,
		Digest:      indexDigest,
		Size:        1,
		Annotations: annotations,
	})}
	set := ocidir.RefSet{Refs: map[string]ocidir.RefSetEntry{ubuntu + ":v1": entry}}

	for _, v := range []any{entry, set} {
		first, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}

		for range 20 {
			if got, err := json.Marshal(v); err != nil || string(got) != string(first) {
				t.Fatalf("Marshal = %s, %v, want %s", got, err, first)
			}
		}
	}
}
