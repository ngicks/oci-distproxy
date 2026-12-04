// Package mediatype tells the media type of a stored manifest.
package mediatype

import (
	"encoding/json"
)

const (
	ImageIndex    = "application/vnd.oci.image.index.v1+json"
	ImageManifest = "application/vnd.oci.image.manifest.v1+json"
)

// OfManifest returns the media type of the manifest body.
//
// The media type is the manifest's mediaType field. The field is optional in
// OCI manifests, and the registry does not store the Content-Type of the
// push. A manifest without it is taken as an image index when it has a
// manifests field and as an image manifest otherwise.
func OfManifest(body []byte) (string, error) {
	var m fields
	if err := json.Unmarshal(body, &m); err != nil {
		return "", err
	}

	switch {
	case m.MediaType != "":
		return m.MediaType, nil
	case m.Manifests != nil:
		return ImageIndex, nil
	default:
		return ImageManifest, nil
	}
}

type fields struct {
	MediaType string          `json:"mediaType"`
	Manifests json.RawMessage `json:"manifests"`
}
