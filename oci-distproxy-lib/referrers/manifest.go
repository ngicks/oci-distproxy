package referrers

import "github.com/opencontainers/go-digest"

type imageIndex struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Manifests     []descriptor `json:"manifests"`
}

type descriptor struct {
	MediaType    string            `json:"mediaType"`
	Digest       digest.Digest     `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType,omitzero"`
	Annotations  map[string]string `json:"annotations,omitzero"`
}

// manifestFields holds the fields of an image manifest or image index that
// the referrers API reads. Other fields are ignored.
type manifestFields struct {
	ArtifactType string            `json:"artifactType"`
	Config       *configField      `json:"config"`
	Subject      *subjectField     `json:"subject"`
	Annotations  map[string]string `json:"annotations"`
}

type configField struct {
	MediaType string `json:"mediaType"`
}

type subjectField struct {
	Digest string `json:"digest"`
}

// subjectDigest returns the subject digest, or "" when the manifest has no
// subject or its digest is malformed.
func (m manifestFields) subjectDigest() digest.Digest {
	if m.Subject == nil {
		return ""
	}

	dgst, err := digest.Parse(m.Subject.Digest)
	if err != nil {
		return ""
	}

	return dgst
}

// describe builds the referrers list descriptor. The spec falls back to the
// config media type for an image manifest without artifactType and omits
// artifactType for such an index.
func (m manifestFields) describe(mediaType string, dgst digest.Digest, size int64) descriptor {
	artifactType := m.ArtifactType
	if artifactType == "" && mediaType != mediaTypeImageIndex && m.Config != nil {
		artifactType = m.Config.MediaType
	}

	return descriptor{
		MediaType:    mediaType,
		Digest:       dgst,
		Size:         size,
		ArtifactType: artifactType,
		Annotations:  m.Annotations,
	}
}
