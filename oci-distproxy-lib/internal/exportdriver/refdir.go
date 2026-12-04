package exportdriver

import (
	"fmt"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/mediatype"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// NewRefDir returns the layout directory of a ref to the manifest body of
// digest dgst. A tag ref passes its tag, which the descriptor carries as
// org.opencontainers.image.ref.name. A digest ref passes "".
func NewRefDir(body []byte, dgst digest.Digest, tag string) (ocidir.OciDirV1, error) {
	mediaType, err := mediatype.OfManifest(body)
	if err != nil {
		return ocidir.OciDirV1{}, fmt.Errorf("manifest %s: %w", dgst, err)
	}

	desc := ocispec.Descriptor{MediaType: mediaType, Digest: dgst, Size: int64(len(body))}
	if tag != "" {
		desc.Annotations = map[string]string{ocispec.AnnotationRefName: tag}
	}

	return ocidir.NewV1(desc), nil
}
