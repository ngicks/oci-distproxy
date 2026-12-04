package registrytest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

// Index is an OCI image index of linux images held in memory.
type Index struct {
	Images         []Image
	Manifest       []byte
	ManifestDigest string
}

// NewIndex builds an image index with one entry per element of arches. The
// image of each entry derives from seed and its architecture.
func NewIndex(t testing.TB, seed string, arches ...string) Index {
	t.Helper()

	idx := indexJson{SchemaVersion: 2, MediaType: MediaTypeImageIndex}

	var images []Image

	for _, arch := range arches {
		img := NewPlatformImage(t, seed, arch)
		images = append(images, img)

		desc := descriptor(MediaTypeImageManifest, img.Manifest)
		desc.Platform = &platformJson{Architecture: arch, Os: "linux"}
		idx.Manifests = append(idx.Manifests, desc)
	}

	manifest, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}

	return Index{Images: images, Manifest: manifest, ManifestDigest: Digest(manifest)}
}

// PushIndex pushes every image of idx by digest and tags the index as tag.
// It returns the Docker-Content-Digest the registry reports for the index.
func PushIndex(t testing.TB, baseUrl, repo, tag string, idx Index) string {
	t.Helper()

	for _, img := range idx.Images {
		Push(t, baseUrl, repo, img.ManifestDigest, img)
	}

	return PushManifest(t, baseUrl, repo, tag, MediaTypeImageIndex, idx.Manifest)
}

// PushManifest puts manifest of mediaType to repo at reference, a tag or a
// digest, and fails the test unless the registry answers 201. It returns the
// Docker-Content-Digest of the response.
func PushManifest(
	t testing.TB,
	baseUrl, repo, reference, mediaType string,
	manifest []byte,
) string {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		baseUrl+"/v2/"+repo+"/manifests/"+reference,
		bytes.NewReader(manifest),
	)
	if err != nil {
		t.Fatalf("new manifest request: %v", err)
	}

	req.Header.Set("Content-Type", mediaType)

	resp, body := Do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest %s:%s: status %d, body %s", repo, reference, resp.StatusCode, body)
	}

	return resp.Header.Get("Docker-Content-Digest")
}

type indexJson struct {
	SchemaVersion int              `json:"schemaVersion"`
	MediaType     string           `json:"mediaType"`
	Manifests     []descriptorJson `json:"manifests"`
}

type platformJson struct {
	Architecture string `json:"architecture"`
	Os           string `json:"os"`
}
