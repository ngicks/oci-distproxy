package distproxy

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestGpgSignatureLayerRefused(t *testing.T) {
	subject := ocidigest.FromString("subject")
	sig := []byte("signature")

	valid := func() ocispec.Manifest {
		return ocispec.Manifest{
			SchemaVersion: 2,
			MediaType:     ocispec.MediaTypeImageManifest,
			ArtifactType:  SignatureArtifactType,
			Config:        ocispec.DescriptorEmptyJSON,
			Layers: []ocispec.Descriptor{{
				MediaType: SignatureLayerMediaType,
				Digest:    ocidigest.FromBytes(sig),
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
			func(m *ocispec.Manifest) { m.Subject.Digest = ocidigest.FromString("other") },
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

			if _, err := signatureLayer(body, subject); err == nil ||
				!strings.Contains(err.Error(), tc.want) {
				t.Errorf("signatureLayer = %v, want an error with %q", err, tc.want)
			}
		})
	}

	body, err := json.Marshal(valid())
	if err != nil {
		t.Fatal(err)
	}

	if layer, err := signatureLayer(body, subject); err != nil ||
		layer.Digest != ocidigest.FromBytes(sig) {
		t.Errorf("signatureLayer of a valid artifact = %+v, %v", layer, err)
	}
}

func TestGpgManifestBytesChecked(t *testing.T) {
	m := testManifest()
	other := []byte(strings.Replace(string(m), `"layers"`, `"layers" `, 1))
	d := digest(m)

	stub := stubRegistry{}
	stub["/v2/repo/manifests/"+d] = stubResponse{body: other}
	stub["/v2/repo/manifests/v1"] = stubResponse{
		header: http.Header{"Docker-Content-Digest": {d}},
		body:   other,
	}

	c := storeClient{h: stub, repo: "repo"}

	for _, ref := range []string{d, "v1"} {
		_, err := c.manifest(t.Context(), ref)
		if err == nil || !strings.Contains(err.Error(), "the store serves bytes of digest "+
			digest(other)) {
			t.Errorf("manifest(%s) = %v, want the bytes refused", ref, err)
		}
	}
}

func TestGpgIndexChildNotServed(t *testing.T) {
	img := newMultiPlatform()

	stub := stubRegistry{}
	stub.manifest("multi", img.index)
	stub.manifest(digest(img.index), img.index)
	stub.manifest(digest(testManifest()), testManifest())

	_, err := storeClient{h: stub, repo: "repo"}.manifestsOf(t.Context(), "multi")
	if err == nil || !strings.Contains(err.Error(), digest(img.platform)) ||
		!strings.Contains(err.Error(), "status 404") {
		t.Errorf("manifestsOf = %v, want the missing child %s", err, digest(img.platform))
	}
}

func TestGpgManifestsOfBounded(t *testing.T) {
	// The index and its children are maxGpgManifests manifests, then one more.
	for _, tc := range []struct {
		children int
		wantErr  bool
	}{
		{maxGpgManifests - 1, false},
		{maxGpgManifests, true},
	} {
		stub := stubRegistry{}
		index := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex}

		for i := range tc.children {
			m := fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"annotations":{"n":"%d"}}`,
				mediaTypeImageManifest, i)
			stub.manifest(digest(m), m)

			index.Manifests = append(index.Manifests, ocispec.Descriptor{
				MediaType: mediaTypeImageManifest,
				Digest:    ocidigest.Digest(digest(m)),
				Size:      int64(len(m)),
			})
		}

		body, err := json.Marshal(index)
		if err != nil {
			t.Fatal(err)
		}

		stub.manifest("big", body)
		stub.manifest(digest(body), body)

		got, err := storeClient{h: stub, repo: "repo"}.manifestsOf(t.Context(), "big")

		switch {
		case tc.wantErr && (err == nil || !strings.Contains(err.Error(), "more than 256 manifests")):
			t.Errorf("%d children: manifestsOf = %v, want the bound", tc.children, err)
		case !tc.wantErr && (err != nil || len(got) != tc.children+1):
			t.Errorf("%d children: manifestsOf = %d manifests, %v; want %d", tc.children,
				len(got), err, tc.children+1)
		}
	}
}

// TestGpgManifestsOfVisited lets a nested index list an index that the walk
// has visited, and checks that the walk returns each manifest once. A true
// cycle cannot be served, because a manifest is read by the digest of its
// bytes and cannot list its own digest.
func TestGpgManifestsOfVisited(t *testing.T) {
	img := newMultiPlatform()

	stub := stubRegistry{}
	for _, m := range [][]byte{img.index, testManifest(), img.platform} {
		stub.manifest(digest(m), m)
	}

	inner := indexOf(t, ocispec.MediaTypeImageIndex, img.index, img.platform)
	root := indexOf(t, ocispec.MediaTypeImageIndex, img.index, inner)

	stub.manifest(digest(inner), inner)
	stub.manifest(digest(root), root)
	stub.manifest("root", root)

	got, err := storeClient{h: stub, repo: "repo"}.manifestsOf(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}

	gotDigests := make([]ocidigest.Digest, 0, len(got))
	for _, m := range got {
		gotDigests = append(gotDigests, m.desc.Digest)
	}

	assertDigests(t, gotDigests, [][]byte{root, img.index, testManifest(), img.platform, inner})
}

func TestGpgReadsCapped(t *testing.T) {
	big := bytes.Repeat([]byte(" "), maxManifestSize+1)
	d := ocidigest.FromBytes(big)

	stub := stubRegistry{}
	stub.manifest(d.String(), big)
	stub["/v2/repo/referrers/"+d.String()+"?"+url.Values{
		"artifactType": {SignatureArtifactType},
	}.Encode()] = stubResponse{body: big}

	c := storeClient{h: stub, repo: "repo"}

	if _, err := c.manifest(t.Context(), d.String()); err == nil ||
		!strings.Contains(err.Error(), "serves more than 4194304 bytes") {
		t.Errorf("manifest = %v, want the cap", err)
	}

	if _, err := c.signatures(t.Context(), d); err == nil ||
		!strings.Contains(err.Error(), "serves more than 4194304 bytes") {
		t.Errorf("signatures = %v, want the cap", err)
	}

	// Exactly maxManifestSize bytes pass.
	limitManifest := padJson(t, fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q}`,
		mediaTypeImageManifest))
	limitPage := padJson(t, fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"manifests":[]}`,
		ocispec.MediaTypeImageIndex))
	ld := ocidigest.FromBytes(limitManifest)

	stub.manifest(ld.String(), limitManifest)
	stub["/v2/repo/referrers/"+ld.String()+"?"+url.Values{
		"artifactType": {SignatureArtifactType},
	}.Encode()] = stubResponse{body: limitPage}

	if m, err := c.manifest(
		t.Context(),
		ld.String(),
	); err != nil ||
		m.desc.Size != maxManifestSize {
		t.Errorf("manifest of exactly the limit = %d bytes, %v", m.desc.Size, err)
	}

	if _, err := c.signatures(t.Context(), ld); err != nil {
		t.Errorf("signatures of a page of exactly the limit = %v", err)
	}

	// The referrer walk of skopeo copy reads without a cap.
	if _, err := getInProcess(
		t.Context(), stub, "/v2/repo/manifests/"+d.String(), manifestAccept, 0,
	); err != nil {
		t.Errorf("getInProcess without a limit = %v", err)
	}
}

// padJson pads the JSON document b with spaces to maxManifestSize bytes.
func padJson(t *testing.T, b []byte) []byte {
	t.Helper()

	return append(b, bytes.Repeat([]byte(" "), maxManifestSize-len(b))...)
}

// indexOf returns an index of the media type mediaType that lists the
// manifests children.
func indexOf(t *testing.T, mediaType string, children ...[]byte) []byte {
	t.Helper()

	index := ocispec.Index{SchemaVersion: 2, MediaType: mediaType}

	for _, c := range children {
		var probe struct {
			MediaType string `json:"mediaType"`
		}

		if err := json.Unmarshal(c, &probe); err != nil {
			t.Fatal(err)
		}

		index.Manifests = append(index.Manifests, ocispec.Descriptor{
			MediaType: probe.MediaType,
			Digest:    ocidigest.Digest(digest(c)),
			Size:      int64(len(c)),
		})
	}

	body, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}

	return body
}
