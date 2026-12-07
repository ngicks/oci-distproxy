package distproxy

import (
	"encoding/json/v2"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

// The names of the signature artifact that gpg sign stores as a referrer of
// each signed manifest.
const (
	// SignatureArtifactType is the artifact type of the signature artifact.
	SignatureArtifactType = simplesigning.ArtifactType
	// SignatureLayerMediaType is the media type of its one layer, which holds
	// the simple signing signature as a binary OpenPGP message.
	SignatureLayerMediaType = simplesigning.LayerMediaType

	// SignatureReferenceAnnotation names the ref the signature was made for.
	SignatureReferenceAnnotation = "io.github.ngicks.oci-distproxy.signature.reference"
	// SignatureFingerprintAnnotation names the fingerprint of the signing
	// key.
	SignatureFingerprintAnnotation = "io.github.ngicks.oci-distproxy.signature.fingerprint"
)

// maxSignatureSize bounds the signature blob read from a store and the
// output of skopeo standalone-sign.
const maxSignatureSize = simplesigning.MaxSignatureSize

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
