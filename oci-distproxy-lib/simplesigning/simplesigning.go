// Package simplesigning names the signature artifacts that hold simple
// signing signatures as referrers of a manifest, and serves them through the
// registry signatures extension that podman and skopeo read.
package simplesigning

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// The names of the signature artifact stored as a referrer of each signed
// manifest.
const (
	// ArtifactType is the artifact type of the signature artifact.
	ArtifactType = "application/vnd.oci-distproxy.simplesigning.v1"
	// LayerMediaType is the media type of its one layer, which holds the
	// simple signing signature as a binary OpenPGP message.
	LayerMediaType = "application/vnd.oci-distproxy.simplesigning.v1+pgp"
)

// The limits of the reads of signatures from a store. A store that exceeds
// one fails the read or loses the signature.
const (
	// MaxManifestSize bounds a manifest read from a store. It is the
	// manifest limit of the registry, so the registry stores no manifest
	// above it.
	MaxManifestSize = 4 << 20
	// MaxSignatures bounds the signature artifacts of one manifest. Each
	// artifact costs a read of a blob, and a verifier checks each signature.
	// Signatures of a few keys for a few refs stay far below it.
	MaxSignatures = 64
	// MaxSignatureSize bounds the signature blob. A simple signing signature
	// is a few hundred bytes.
	MaxSignatureSize = 1 << 20
)

// ErrManifestTooLarge is matched by the error of ManifestReader for a
// manifest larger than the limit of the read.
var ErrManifestTooLarge = errors.New("manifest above the size limit")

// SignatureLayer returns the descriptor of the signature blob of the
// artifact manifest body, and refuses a body that is no signature artifact
// of subject.
//
// The size of the descriptor is not checked against MaxSignatureSize. The
// reader of the blob checks it.
func SignatureLayer(body []byte, subject digest.Digest) (ocispec.Descriptor, error) {
	var m ocispec.Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return ocispec.Descriptor{}, err
	}

	switch {
	case m.ArtifactType != ArtifactType:
		return ocispec.Descriptor{}, fmt.Errorf("artifact type %q is not %q",
			m.ArtifactType, ArtifactType)
	case m.Subject == nil || m.Subject.Digest != subject:
		return ocispec.Descriptor{}, errors.New("the subject is not the signed manifest")
	case len(m.Layers) != 1 || m.Layers[0].MediaType != LayerMediaType:
		return ocispec.Descriptor{}, fmt.Errorf("want one layer of media type %q",
			LayerMediaType)
	}

	if err := m.Layers[0].Digest.Validate(); err != nil {
		return ocispec.Descriptor{}, err
	}

	return m.Layers[0], nil
}
