package distproxy

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// The names of the signature artifact that gpg sign stores as a referrer of
// each signed manifest.
const (
	// SignatureArtifactType is the artifact type of the signature artifact.
	SignatureArtifactType = "application/vnd.oci-distproxy.simplesigning.v1"
	// SignatureLayerMediaType is the media type of its one layer, which holds
	// the simple signing signature as a binary OpenPGP message.
	SignatureLayerMediaType = "application/vnd.oci-distproxy.simplesigning.v1+pgp"

	// SignatureReferenceAnnotation names the ref the signature was made for.
	SignatureReferenceAnnotation = "io.github.ngicks.oci-distproxy.signature.reference"
	// SignatureFingerprintAnnotation names the fingerprint of the signing
	// key.
	SignatureFingerprintAnnotation = "io.github.ngicks.oci-distproxy.signature.fingerprint"
)

// maxSignatureSize bounds the signature blob read from a store. A simple
// signing signature is a few hundred bytes.
const maxSignatureSize = 1 << 20

// signatureArtifact returns the artifact manifest that holds sig as a
// signature of subject, made for the ref identity with the key fingerprint.
//
// The annotations help a reader of the store only. Anyone who can write to
// the store can write them, so verification never reads them: skopeo checks
// the ref, the key and the manifest digest inside the signed message.
func signatureArtifact(
	subject ocispec.Descriptor,
	sig []byte,
	identity, fingerprint string,
) ([]byte, error) {
	m := ocispec.Manifest{
		SchemaVersion: 2,
		MediaType:     ocispec.MediaTypeImageManifest,
		ArtifactType:  SignatureArtifactType,
		Config:        ocispec.DescriptorEmptyJSON,
		Layers: []ocispec.Descriptor{{
			MediaType: SignatureLayerMediaType,
			Digest:    ocidigest.FromBytes(sig),
			Size:      int64(len(sig)),
		}},
		Subject: &ocispec.Descriptor{
			MediaType: subject.MediaType,
			Digest:    subject.Digest,
			Size:      subject.Size,
		},
		Annotations: map[string]string{
			SignatureReferenceAnnotation:   identity,
			SignatureFingerprintAnnotation: fingerprint,
		},
	}

	return json.Marshal(m, json.Deterministic(true))
}

// signatureLayer returns the descriptor of the signature blob of the
// artifact manifest body, and refuses a body that is no signature artifact
// of subject.
func signatureLayer(body []byte, subject ocidigest.Digest) (ocispec.Descriptor, error) {
	var m ocispec.Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return ocispec.Descriptor{}, err
	}

	switch {
	case m.ArtifactType != SignatureArtifactType:
		return ocispec.Descriptor{}, fmt.Errorf("artifact type %q is not %q",
			m.ArtifactType, SignatureArtifactType)
	case m.Subject == nil || m.Subject.Digest != subject:
		return ocispec.Descriptor{}, errors.New("the subject is not the signed manifest")
	case len(m.Layers) != 1 || m.Layers[0].MediaType != SignatureLayerMediaType:
		return ocispec.Descriptor{}, fmt.Errorf("want one layer of media type %q",
			SignatureLayerMediaType)
	}

	if err := m.Layers[0].Digest.Validate(); err != nil {
		return ocispec.Descriptor{}, err
	}

	return m.Layers[0], nil
}
