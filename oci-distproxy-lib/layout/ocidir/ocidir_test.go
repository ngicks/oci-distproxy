package ocidir_test

import (
	"bytes"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

const skopeoDir = "../modoci/testdata/skopeo"

func TestDecodeSkopeoOutput(t *testing.T) {
	d, err := ocidir.Decode(fold(t, readFile(t, "oci-layout"), readFile(t, "index.json")))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if _, ok := d.(ocidir.OciDirV1); !ok {
		t.Fatalf("Decode returned %T, want OciDirV1", d)
	}

	if v := d.LayoutVersion(); v != "1.0.0" {
		t.Errorf("LayoutVersion = %q, want 1.0.0", v)
	}

	desc, err := d.Descriptor()
	if err != nil {
		t.Fatalf("Descriptor: %v", err)
	}

	want := digest.Digest(
		"sha256:f97baa533a26513c453a362be331a43eb60214302f449c16571b23cea141dce4",
	)
	if desc.Digest != want || desc.Size != 610 ||
		desc.MediaType != ocispec.MediaTypeImageManifest ||
		desc.Annotations[ocispec.AnnotationRefName] != "latest" {
		t.Errorf("Descriptor = %+v", desc)
	}
}

// TestNewV1MatchesSkopeo checks that NewV1 writes the same bytes as skopeo
// does for the same descriptor, so skopeo and this module agree on the files
// of a ref directory.
func TestNewV1MatchesSkopeo(t *testing.T) {
	d := ocidir.NewV1(ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageManifest,
		Digest: digest.Digest(
			"sha256:f97baa533a26513c453a362be331a43eb60214302f449c16571b23cea141dce4",
		),
		Size:        610,
		Annotations: map[string]string{ocispec.AnnotationRefName: "latest"},
	})

	for _, tc := range []struct {
		file string
		v    any
	}{
		{ocispec.ImageLayoutFile, d.Layout},
		{ocispec.ImageIndexFile, d.Index},
	} {
		got, err := json.Marshal(tc.v)
		if err != nil {
			t.Fatalf("marshal %s: %v", tc.file, err)
		}

		if want := bytes.TrimSpace(readFile(t, tc.file)); !bytes.Equal(got, want) {
			t.Errorf("%s:\ngot  %s\nwant %s", tc.file, got, want)
		}
	}
}

func TestDecodeRoundTrip(t *testing.T) {
	want := ocidir.NewV1(ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageIndex,
		Digest:    digest.FromString("index"),
		Size:      5,
	})

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	got, err := ocidir.Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	gotDesc, err := got.Descriptor()
	if err != nil {
		t.Fatalf("Descriptor: %v", err)
	}

	if wantDesc, _ := want.Descriptor(); gotDesc.Digest != wantDesc.Digest ||
		gotDesc.Size != wantDesc.Size || gotDesc.MediaType != wantDesc.MediaType {
		t.Errorf("Descriptor = %+v, want %+v", gotDesc, wantDesc)
	}
}

func TestDecodeKeepsUnknownFields(t *testing.T) {
	raw := `{"oci-layout":{"imageLayoutVersion":"1.1.0","extra":true},` +
		`"index.json":{"schemaVersion":2,"manifests":[` +
		`{"mediaType":"m","digest":"` + digest.FromString("x").String() + `","size":1,"new":1}]},` +
		`"other":{}}`

	d, err := ocidir.Decode([]byte(raw))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if d.LayoutVersion() != "1.1.0" {
		t.Errorf("LayoutVersion = %q, want 1.1.0", d.LayoutVersion())
	}
}

func TestDecodeRejectsVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		layout  string
		message string
	}{
		{"other major", `{"imageLayoutVersion":"2.0.0"}`, `"2.0.0"`},
		{"malformed", `{"imageLayoutVersion":"1.0"}`, `"1.0"`},
		{"leading zero", `{"imageLayoutVersion":"01.0.0"}`, `"01.0.0"`},
		{"missing", `{}`, "no imageLayoutVersion"},
		{"null", `null`, "no imageLayoutVersion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"oci-layout":` + tc.layout + `,"index.json":{"schemaVersion":2,"manifests":[]}}`

			_, err := ocidir.Decode([]byte(raw))
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Errorf("Decode: error %v, want one naming %s", err, tc.message)
			}
		})
	}
}

func TestDescriptorNeedsOneEntry(t *testing.T) {
	d := ocidir.NewV1(ocispec.Descriptor{})
	d.Index.Manifests = append(d.Index.Manifests, ocispec.Descriptor{})

	if _, err := d.Descriptor(); err == nil {
		t.Error("Descriptor with two entries: want an error")
	}

	d.Index.Manifests = nil

	if _, err := d.Descriptor(); err == nil {
		t.Error("Descriptor with no entry: want an error")
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(skopeoDir, name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	return b
}

// fold builds the folded form Decode takes from the two files of a layout
// directory.
func fold(t *testing.T, layout, index []byte) []byte {
	t.Helper()

	var b bytes.Buffer

	b.WriteString(`{"oci-layout":`)
	b.Write(bytes.TrimSpace(layout))
	b.WriteString(`,"index.json":`)
	b.Write(bytes.TrimSpace(index))
	b.WriteString(`}`)

	return b.Bytes()
}
