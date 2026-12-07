package simplesigning_test

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

func TestSignatureLayer(t *testing.T) {
	subject := digest.FromString("subject")
	sig := []byte("signature")

	valid := func() ocispec.Manifest {
		return ocispec.Manifest{
			SchemaVersion: 2,
			MediaType:     ocispec.MediaTypeImageManifest,
			ArtifactType:  simplesigning.ArtifactType,
			Config:        ocispec.DescriptorEmptyJSON,
			Layers: []ocispec.Descriptor{{
				MediaType: simplesigning.LayerMediaType,
				Digest:    digest.FromBytes(sig),
				Size:      int64(len(sig)),
			}},
			Subject: &ocispec.Descriptor{MediaType: ocispec.MediaTypeImageIndex, Digest: subject},
		}
	}

	for _, tc := range []struct {
		name   string
		change func(m *ocispec.Manifest)
		want   string
	}{
		{"artifact type", func(m *ocispec.Manifest) { m.ArtifactType = "x/y" }, "artifact type"},
		{"no subject", func(m *ocispec.Manifest) { m.Subject = nil }, "subject"},
		{
			"another subject",
			func(m *ocispec.Manifest) { m.Subject.Digest = digest.FromString("other") },
			"subject",
		},
		{"no layer", func(m *ocispec.Manifest) { m.Layers = nil }, "want one layer"},
		{
			"two layers",
			func(m *ocispec.Manifest) { m.Layers = append(m.Layers, m.Layers[0]) },
			"want one layer",
		},
		{
			"layer media type",
			func(m *ocispec.Manifest) { m.Layers[0].MediaType = "application/octet-stream" },
			"want one layer",
		},
		{
			"invalid layer digest",
			func(m *ocispec.Manifest) { m.Layers[0].Digest = "sha256:short" },
			"invalid checksum digest length",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := valid()
			tc.change(&m)

			body, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := simplesigning.SignatureLayer(body, subject); err == nil ||
				!strings.Contains(err.Error(), tc.want) {
				t.Errorf("SignatureLayer = %v, want an error with %q", err, tc.want)
			}
		})
	}

	body, err := json.Marshal(valid())
	if err != nil {
		t.Fatal(err)
	}

	if layer, err := simplesigning.SignatureLayer(body, subject); err != nil ||
		layer.Digest != digest.FromBytes(sig) {
		t.Errorf("SignatureLayer of a valid artifact = %+v, %v", layer, err)
	}
}
