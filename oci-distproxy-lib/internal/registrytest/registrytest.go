// Package registrytest pushes and pulls OCI images over the distribution
// HTTP API with plain net/http, for tests that exercise a running registry.
package registrytest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"
)

const (
	MediaTypeImageManifest = "application/vnd.oci.image.manifest.v1+json"
	MediaTypeImageIndex    = "application/vnd.oci.image.index.v1+json"
	MediaTypeImageConfig   = "application/vnd.oci.image.config.v1+json"
	MediaTypeImageLayer    = "application/vnd.oci.image.layer.v1.tar"
	MediaTypeEmptyJson     = "application/vnd.oci.empty.v1+json"
)

// Image is a single-layer OCI image held in memory.
type Image struct {
	Config         []byte
	Layer          []byte
	Manifest       []byte
	ManifestDigest string
}

// NewImage builds an image whose content is derived from seed, so distinct
// seeds give distinct digests.
func NewImage(t testing.TB, seed string) Image {
	t.Helper()

	return NewPlatformImage(t, seed, "amd64")
}

// NewPlatformImage builds an image for linux on arch whose content is
// derived from seed and arch.
func NewPlatformImage(t testing.TB, seed, arch string) Image {
	t.Helper()

	config := fmt.Appendf(nil,
		`{"architecture":%q,"os":"linux",`+
			`"rootfs":{"type":"layers","diff_ids":[]},"config":{"Labels":{"seed":%q}}}`,
		arch, seed,
	)
	layer := []byte("layer content for " + seed)

	manifest, err := json.Marshal(manifestJson{
		SchemaVersion: 2,
		MediaType:     MediaTypeImageManifest,
		Config:        descriptor(MediaTypeImageConfig, config),
		Layers:        []descriptorJson{descriptor(MediaTypeImageLayer, layer)},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}

	return Image{
		Config:         config,
		Layer:          layer,
		Manifest:       manifest,
		ManifestDigest: Digest(manifest),
	}
}

// NewArtifact builds an artifact manifest of artifactType whose subject is
// the manifest of subject. Its config is the empty JSON blob and its single
// layer derives from seed. The manifest carries the annotation seed=<seed>.
func NewArtifact(t testing.TB, seed, artifactType string, subject Image) Image {
	t.Helper()

	return NewArtifactFor(t, seed, artifactType, MediaTypeImageManifest, subject.Manifest)
}

// NewArtifactFor is NewArtifact for a subject manifest of any media type.
func NewArtifactFor(
	t testing.TB,
	seed, artifactType, subjectMediaType string,
	subjectManifest []byte,
) Image {
	t.Helper()

	config := []byte("{}")
	layer := []byte("artifact content for " + seed)
	subjectDesc := descriptor(subjectMediaType, subjectManifest)

	manifest, err := json.Marshal(manifestJson{
		SchemaVersion: 2,
		MediaType:     MediaTypeImageManifest,
		ArtifactType:  artifactType,
		Config:        descriptor(MediaTypeEmptyJson, config),
		Layers:        []descriptorJson{descriptor(MediaTypeImageLayer, layer)},
		Subject:       &subjectDesc,
		Annotations:   map[string]string{"seed": seed},
	})
	if err != nil {
		t.Fatalf("marshal artifact manifest: %v", err)
	}

	return Image{
		Config:         config,
		Layer:          layer,
		Manifest:       manifest,
		ManifestDigest: Digest(manifest),
	}
}

// Digest returns the sha256 digest string of b.
func Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Push uploads the blobs of img to repo and tags its manifest as tag.
// It returns the Docker-Content-Digest the registry reports for the manifest.
func Push(t testing.TB, baseUrl, repo, tag string, img Image) string {
	t.Helper()

	PushBlob(t, baseUrl, repo, img.Config)
	PushBlob(t, baseUrl, repo, img.Layer)

	return PushManifest(t, baseUrl, repo, tag, MediaTypeImageManifest, img.Manifest)
}

// PushBlob uploads content to repo with a monolithic POST then PUT upload.
func PushBlob(t testing.TB, baseUrl, repo string, content []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		baseUrl+"/v2/"+repo+"/blobs/uploads/",
		nil,
	)
	if err != nil {
		t.Fatalf("new upload request: %v", err)
	}

	resp, body := Do(t, req)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST upload %s: status %d, body %s", repo, resp.StatusCode, body)
	}

	location, err := resp.Location()
	if err != nil {
		t.Fatalf("POST upload %s: Location: %v", repo, err)
	}

	putUrl := withQuery(location, "digest", Digest(content))

	req, err = http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		putUrl.String(),
		bytes.NewReader(content),
	)
	if err != nil {
		t.Fatalf("new blob put request: %v", err)
	}

	req.Header.Set("Content-Type", "application/octet-stream")

	resp, body = Do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT blob %s: status %d, body %s", repo, resp.StatusCode, body)
	}
}

// GetManifest fetches the manifest of repo at reference, a tag or a digest.
func GetManifest(t testing.TB, baseUrl, repo, reference string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodGet,
		baseUrl+"/v2/"+repo+"/manifests/"+reference,
		nil,
	)
	if err != nil {
		t.Fatalf("new manifest get request: %v", err)
	}

	req.Header.Set("Accept", MediaTypeImageManifest+", "+MediaTypeImageIndex)

	return Do(t, req)
}

// HeadBlob asks whether repo holds the blob dgst.
func HeadBlob(t testing.TB, baseUrl, repo, dgst string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodHead,
		baseUrl+"/v2/"+repo+"/blobs/"+dgst,
		nil,
	)
	if err != nil {
		t.Fatalf("new blob head request: %v", err)
	}

	resp, _ := Do(t, req)

	return resp
}

// DeleteBlob deletes the blob dgst of repo.
func DeleteBlob(t testing.TB, baseUrl, repo, dgst string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodDelete,
		baseUrl+"/v2/"+repo+"/blobs/"+dgst,
		nil,
	)
	if err != nil {
		t.Fatalf("new blob delete request: %v", err)
	}

	return Do(t, req)
}

// GetBlob fetches the blob of repo with digest dgst.
func GetBlob(t testing.TB, baseUrl, repo, dgst string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodGet,
		baseUrl+"/v2/"+repo+"/blobs/"+dgst,
		nil,
	)
	if err != nil {
		t.Fatalf("new blob get request: %v", err)
	}

	return Do(t, req)
}

// DeleteManifest deletes the manifest of repo at reference, a tag or a digest.
func DeleteManifest(t testing.TB, baseUrl, repo, reference string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodDelete,
		baseUrl+"/v2/"+repo+"/manifests/"+reference,
		nil,
	)
	if err != nil {
		t.Fatalf("new manifest delete request: %v", err)
	}

	return Do(t, req)
}

// GetReferrers fetches the referrers list of the manifest dgst in repo.
// A non-empty artifactType filters the list.
func GetReferrers(t testing.TB, baseUrl, repo, dgst, artifactType string) (*http.Response, []byte) {
	t.Helper()

	u := baseUrl + "/v2/" + repo + "/referrers/" + dgst
	if artifactType != "" {
		u += "?" + url.Values{"artifactType": {artifactType}}.Encode()
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	if err != nil {
		t.Fatalf("new referrers request: %v", err)
	}

	return Do(t, req)
}

// Do sends req and returns the response with its body fully read.
func Do(t testing.TB, req *http.Request) (*http.Response, []byte) {
	t.Helper()

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", req.Method, req.URL, err)
	}

	return resp, body
}

// client bounds every request, because the request context of a test only
// ends after the test returns and a hung server would otherwise stall the
// test until the go test timeout.
var client = &http.Client{Timeout: time.Minute}

type manifestJson struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType,omitzero"`
	Config        descriptorJson    `json:"config"`
	Layers        []descriptorJson  `json:"layers"`
	Subject       *descriptorJson   `json:"subject,omitzero"`
	Annotations   map[string]string `json:"annotations,omitzero"`
}

type descriptorJson struct {
	MediaType string        `json:"mediaType"`
	Digest    string        `json:"digest"`
	Size      int           `json:"size"`
	Platform  *platformJson `json:"platform,omitzero"`
}

func descriptor(mediaType string, content []byte) descriptorJson {
	return descriptorJson{MediaType: mediaType, Digest: Digest(content), Size: len(content)}
}

// withQuery keeps the existing query of u because the registry encodes the
// upload state in it.
func withQuery(u *url.URL, key, value string) *url.URL {
	q := u.Query()
	q.Set(key, value)

	out := *u
	out.RawQuery = q.Encode()

	return &out
}
