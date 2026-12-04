// Package ocidir describes a ref of an export store: the content of one OCI
// image layout directory that holds an oci-layout file and an index.json
// with exactly one entry.
package ocidir

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"regexp"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// OciDir is the folded content of one OCI image layout directory of any version.
type OciDir interface {
	LayoutVersion() string
	// Descriptor returns the single entry of the index.
	Descriptor() (ocispec.Descriptor, error)
	ociDir()
}

// OciDirV1 is the content of an OCI image layout directory, version 1.
type OciDirV1 struct {
	Layout ocispec.ImageLayout `json:"oci-layout"`
	Index  ocispec.Index       `json:"index.json"`
}

// NewV1 returns the layout directory content whose index holds desc only.
func NewV1(desc ocispec.Descriptor) OciDirV1 {
	return OciDirV1{
		Layout: ocispec.ImageLayout{Version: ocispec.ImageLayoutVersion},
		Index: ocispec.Index{
			Versioned: specs.Versioned{SchemaVersion: 2},
			MediaType: ocispec.MediaTypeImageIndex,
			Manifests: []ocispec.Descriptor{desc},
		},
	}
}

func (d OciDirV1) LayoutVersion() string {
	return d.Layout.Version
}

func (d OciDirV1) Descriptor() (ocispec.Descriptor, error) {
	if n := len(d.Index.Manifests); n != 1 {
		return ocispec.Descriptor{}, fmt.Errorf("ocidir: index.json has %d entries, want 1", n)
	}

	return d.Index.Manifests[0], nil
}

func (OciDirV1) ociDir() {}

// Decode picks the type from "oci-layout".imageLayoutVersion.
//
// The major version selects the type, because a minor or patch release of
// the image layout only adds fields that a reader may ignore. Unknown fields
// are kept out of the result without an error for the same reason.
func Decode(raw []byte) (OciDir, error) {
	var probe versionProbe
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("ocidir: decode: %w", err)
	}

	version := probe.Layout.Version
	if version == "" {
		return nil, errors.New("ocidir: oci-layout has no imageLayoutVersion")
	}

	m := semverRegexp.FindStringSubmatch(version)
	if m == nil {
		return nil, fmt.Errorf("ocidir: malformed imageLayoutVersion %q", version)
	}

	switch m[1] {
	case "1":
		var d OciDirV1
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("ocidir: decode imageLayoutVersion %s: %w", version, err)
		}

		return d, nil
	default:
		return nil, fmt.Errorf("ocidir: unsupported imageLayoutVersion %q", version)
	}
}

var semverRegexp = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$`)

type versionProbe struct {
	Layout ocispec.ImageLayout `json:"oci-layout"`
}
