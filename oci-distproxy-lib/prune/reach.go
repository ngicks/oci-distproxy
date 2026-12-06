package prune

import (
	"context"
	"encoding/json"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/mediatype"
)

// reach marks the blobs reachable from the roots of a store.
type reach struct {
	inner    storagedriver.StorageDriver
	blobPath func(digest.Digest) string
	// reachable holds every reachable digest. expanded holds the manifests
	// already read. They differ because a digest reached as a layer may also
	// be a manifest that another edge reaches.
	reachable map[digest.Digest]struct{}
	expanded  map[digest.Digest]struct{}
}

func newReach(inner storagedriver.StorageDriver, blobPath func(digest.Digest) string) *reach {
	return &reach{
		inner:     inner,
		blobPath:  blobPath,
		reachable: map[digest.Digest]struct{}{},
		expanded:  map[digest.Digest]struct{}{},
	}
}

func (r *reach) marked(dgst digest.Digest) bool {
	_, ok := r.reachable[dgst]
	return ok
}

// root marks the manifest dgst and everything it reaches. from names the
// ref or referrer the root comes from, for errors.
func (r *reach) root(ctx context.Context, dgst digest.Digest, from string) error {
	if err := dgst.Validate(); err != nil {
		return fmt.Errorf("prune: %s: digest %q: %w", from, dgst, err)
	}

	stack := []digest.Digest{dgst}

	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}

		next := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if _, ok := r.expanded[next]; ok {
			continue
		}

		r.expanded[next] = struct{}{}
		r.reachable[next] = struct{}{}

		children, err := r.manifest(ctx, next)
		if err != nil {
			return fmt.Errorf("prune: %s: %w", from, err)
		}

		stack = append(stack, children...)
	}

	return nil
}

// manifest marks the config and layers of the manifest dgst and returns the
// children of an index, which are manifests themselves.
func (r *reach) manifest(ctx context.Context, dgst digest.Digest) ([]digest.Digest, error) {
	p := r.blobPath(dgst)

	body, err := r.inner.GetContent(ctx, p)
	if exportdriver.IsNotFound(err) {
		// A store may hold a subset of the platforms of an index, and a ref
		// whose manifest is gone references nothing that could be lost.
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", p, err)
	}

	mediaType, err := mediatype.OfManifest(body)
	if err != nil {
		return nil, fmt.Errorf("decode manifest %s: %w", p, err)
	}

	if !isKnownManifestType(mediaType) {
		return nil, fmt.Errorf(
			"manifest %s has media type %q, which prune does not know",
			p,
			mediaType,
		)
	}

	// encoding/json matches field names without regard to case, as the
	// registry does when it accepts a manifest. A stricter decoder would
	// miss blobs that the registry links.
	var m manifestFields
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("decode manifest %s: %w", p, err)
	}

	// The union of the fields is marked whatever the media type says, so a
	// manifest that mixes them never loses a blob.
	leaves := m.Layers
	if m.Config != nil {
		leaves = append(leaves, *m.Config)
	}

	for _, d := range leaves {
		if err := d.Digest.Validate(); err != nil {
			return nil, fmt.Errorf("manifest %s: descriptor digest %q: %w", p, d.Digest, err)
		}

		r.reachable[d.Digest] = struct{}{}
	}

	children := make([]digest.Digest, 0, len(m.Manifests))

	for _, d := range m.Manifests {
		if err := d.Digest.Validate(); err != nil {
			return nil, fmt.Errorf("manifest %s: descriptor digest %q: %w", p, d.Digest, err)
		}

		children = append(children, d.Digest)
	}

	return children, nil
}

// manifestFields holds the descriptors of an index or a manifest that own
// blobs. subject is left out: a referrer does not own its subject.
type manifestFields struct {
	Manifests []ocispec.Descriptor `json:"manifests"`
	Config    *ocispec.Descriptor  `json:"config"`
	Layers    []ocispec.Descriptor `json:"layers"`
}

// isKnownManifestType reports whether manifestFields names every blob of a
// manifest of mediaType. A manifest of another type may name blobs
// elsewhere, such as the fsLayers of a docker schema 1 manifest, so prune
// refuses it.
func isKnownManifestType(mediaType string) bool {
	switch mediaType {
	case mediatype.ImageIndex,
		mediatype.ImageManifest,
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.docker.distribution.manifest.v2+json":
		return true
	default:
		return false
	}
}
