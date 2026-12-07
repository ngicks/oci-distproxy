package distproxy

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

// storeClient reads and writes one stored repository through the handler of
// a session, in process.
type storeClient struct {
	h    http.Handler
	repo string
}

// gpgManifest is a manifest as the store holds it.
type gpgManifest struct {
	// desc holds the media type, the digest and the size of body.
	desc ocispec.Descriptor
	body []byte
}

// The limits of the reads of gpg sign and gpg verify. A store that exceeds
// one fails the image. A limit bounds the bytes that the wrapper keeps and
// hands on. The in-process handler of the store may build a larger response
// before the limit applies.
const (
	// maxManifestSize bounds a manifest and a page of the referrers API. It
	// is the manifest limit of the registry, so that the registry stores no
	// manifest above it.
	maxManifestSize = simplesigning.MaxManifestSize
	// maxGpgManifests bounds the manifests reachable from one ref. The
	// manifests stay in memory while the ref is handled, so the bound also
	// bounds that memory at maxGpgManifests times maxManifestSize.
	maxGpgManifests = 256
	// maxGpgSignatures bounds the signature artifacts of one manifest. Each
	// artifact costs a skopeo run, so a store that lists many could keep a
	// run starting skopeo for hours.
	maxGpgSignatures = simplesigning.MaxSignatures
)

// manifestsOf returns the manifest that ref names and every manifest
// reachable from it through image indexes, nested indexes included, each
// with the exact bytes of the store. A manifest listed twice is returned
// once. The order is depth first with each index before its children, in
// the order of the index.
//
// More than maxGpgManifests manifests fail, so that a store cannot make a
// run read without end.
func (c storeClient) manifestsOf(ctx context.Context, ref string) ([]gpgManifest, error) {
	root, err := c.manifest(ctx, ref)
	if err != nil {
		return nil, err
	}

	var (
		out     []gpgManifest
		visited = map[ocidigest.Digest]bool{}
		visit   func(m gpgManifest) error
	)

	visit = func(m gpgManifest) error {
		if visited[m.desc.Digest] {
			return nil
		}

		if len(out) == maxGpgManifests {
			return fmt.Errorf("manifest %s@%s: the image reaches more than %d manifests",
				c.repo, root.desc.Digest, maxGpgManifests)
		}

		visited[m.desc.Digest] = true
		out = append(out, m)

		children, err := indexChildren(m.body)
		if err != nil {
			return fmt.Errorf("manifest %s@%s: %w", c.repo, m.desc.Digest, err)
		}

		for _, d := range children {
			if visited[d] {
				continue
			}

			child, err := c.manifest(ctx, d.String())
			if err != nil {
				return err
			}

			if err := visit(child); err != nil {
				return err
			}
		}

		return nil
	}

	if err := visit(root); err != nil {
		return nil, err
	}

	return out, nil
}

// manifest reads the manifest of ref, a tag or a digest, by its digest and
// checks that the bytes hash to that digest. The signed bytes must be the
// stored bytes, because a signature names their digest. A manifest above
// maxManifestSize fails.
func (c storeClient) manifest(ctx context.Context, ref string) (gpgManifest, error) {
	d, err := ocidigest.Parse(ref)
	if err != nil {
		// ref is a tag.
		resp, err := getInProcess(ctx, c.h, c.manifestPath(ref), manifestAccept, maxManifestSize)
		if err != nil {
			return gpgManifest{}, fmt.Errorf("manifest %s:%s: %w", c.repo, ref, err)
		}

		d = ocidigest.FromBytes(resp.body.Bytes())
		if header := resp.Header().Get("Docker-Content-Digest"); header != "" {
			if d, err = ocidigest.Parse(header); err != nil {
				return gpgManifest{}, fmt.Errorf(
					"manifest %s:%s: Docker-Content-Digest: %w", c.repo, ref, err)
			}
		}
	}

	resp, err := getInProcess(
		ctx, c.h, c.manifestPath(d.String()), manifestAccept, maxManifestSize,
	)
	if err != nil {
		return gpgManifest{}, fmt.Errorf("manifest %s@%s: %w", c.repo, d, err)
	}

	body := resp.body.Bytes()
	if got := d.Algorithm().FromBytes(body); got != d {
		return gpgManifest{}, fmt.Errorf(
			"manifest %s@%s: the store serves bytes of digest %s", c.repo, d, got)
	}

	mediaType := resp.Header().Get("Content-Type")
	if mediaType == "" {
		var probe struct {
			MediaType string `json:"mediaType"`
		}

		if err := json.Unmarshal(body, &probe); err != nil {
			return gpgManifest{}, fmt.Errorf("manifest %s@%s: %w", c.repo, d, err)
		}

		mediaType = probe.MediaType
	}

	return gpgManifest{
		desc: ocispec.Descriptor{MediaType: mediaType, Digest: d, Size: int64(len(body))},
		body: body,
	}, nil
}

// signatures lists the signature artifacts among the referrers of d. The
// server filters by artifact type, and signatures filters again, because a
// server may ignore the filter. A page above maxManifestSize fails, and so do
// more than maxGpgSignatures artifacts.
func (c storeClient) signatures(
	ctx context.Context,
	d ocidigest.Digest,
) ([]ocispec.Descriptor, error) {
	descs, err := listReferrers(ctx, c.h, c.repo, d, SignatureArtifactType, maxManifestSize)
	if err != nil {
		return nil, err
	}

	var out []ocispec.Descriptor

	for _, desc := range descs {
		if desc.ArtifactType == SignatureArtifactType {
			out = append(out, desc)
		}
	}

	if len(out) > maxGpgSignatures {
		return nil, fmt.Errorf("referrers of %s@%s: more than %d signature artifacts",
			c.repo, d, maxGpgSignatures)
	}

	return out, nil
}

// signature reads the signature that the artifact desc holds for subject. It
// refuses an artifact that is no signature of subject and a blob that is
// larger than maxSignatureSize or does not match its descriptor.
func (c storeClient) signature(
	ctx context.Context,
	desc ocispec.Descriptor,
	subject ocidigest.Digest,
) ([]byte, error) {
	m, err := c.manifest(ctx, desc.Digest.String())
	if err != nil {
		return nil, err
	}

	layer, err := simplesigning.SignatureLayer(m.body, subject)
	if err != nil {
		return nil, fmt.Errorf("signature %s: %w", desc.Digest, err)
	}

	sig, err := c.blob(ctx, layer)
	if err != nil {
		return nil, fmt.Errorf("signature %s: %w", desc.Digest, err)
	}

	return sig, nil
}

// blob reads the blob of desc, at most maxSignatureSize bytes, and checks
// its size and digest.
func (c storeClient) blob(ctx context.Context, desc ocispec.Descriptor) ([]byte, error) {
	if desc.Size > maxSignatureSize {
		return nil, fmt.Errorf("blob %s: size %d is above the limit of %d bytes",
			desc.Digest, desc.Size, maxSignatureSize)
	}

	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, "/v2/"+c.repo+"/blobs/"+desc.Digest.String(), nil,
	)
	if err != nil {
		return nil, err
	}

	resp := &cappedResponse{limit: maxSignatureSize}
	c.h.ServeHTTP(resp, req)

	switch {
	case resp.over:
		return nil, fmt.Errorf("blob %s: the store serves more than %d bytes",
			desc.Digest, maxSignatureSize)
	case resp.statusCode() != http.StatusOK:
		return nil, fmt.Errorf("blob %s: GET: status %d: %s",
			desc.Digest, resp.statusCode(), strings.TrimSpace(resp.body.String()))
	}

	body := resp.body.Bytes()
	if int64(len(body)) != desc.Size || desc.Digest.Algorithm().FromBytes(body) != desc.Digest {
		return nil, fmt.Errorf("blob %s: the store serves %d bytes that do not match it",
			desc.Digest, len(body))
	}

	return body, nil
}

// pushBlob uploads content unless the repository holds it, with a
// monolithic POST then PUT upload.
func (c storeClient) pushBlob(ctx context.Context, content []byte) error {
	d := ocidigest.FromBytes(content)
	blobPath := "/v2/" + c.repo + "/blobs/" + d.String()

	if resp, err := c.send(ctx, http.MethodHead, blobPath, "", nil); err != nil {
		return err
	} else if resp.statusCode() == http.StatusOK {
		return nil
	}

	resp, err := c.send(ctx, http.MethodPost, "/v2/"+c.repo+"/blobs/uploads/", "", nil)
	if err != nil {
		return err
	}

	if resp.statusCode() != http.StatusAccepted {
		return fmt.Errorf("blob %s: POST upload: status %d: %s",
			d, resp.statusCode(), strings.TrimSpace(resp.body.String()))
	}

	location, err := url.Parse(resp.Header().Get("Location"))
	if err != nil || location.Path == "" {
		return fmt.Errorf("blob %s: POST upload: Location %q: %w",
			d, resp.Header().Get("Location"), errors.Join(err, errors.New("no path")))
	}

	// The registry keeps the upload state in the query, so it is kept. The
	// handler runs in process, so only the path and the query matter.
	q := location.Query()
	q.Set("digest", d.String())
	location.RawQuery = q.Encode()

	resp, err = c.send(ctx, http.MethodPut, location.RequestURI(), "application/octet-stream",
		content)
	if err != nil {
		return err
	}

	if resp.statusCode() != http.StatusCreated {
		return fmt.Errorf("blob %s: PUT upload: status %d: %s",
			d, resp.statusCode(), strings.TrimSpace(resp.body.String()))
	}

	return nil
}

// pushManifest stores body by its digest.
func (c storeClient) pushManifest(ctx context.Context, mediaType string, body []byte) error {
	d := ocidigest.FromBytes(body)

	resp, err := c.send(ctx, http.MethodPut, c.manifestPath(d.String()), mediaType, body)
	if err != nil {
		return err
	}

	if resp.statusCode() != http.StatusCreated {
		return fmt.Errorf("manifest %s: PUT: status %d: %s",
			d, resp.statusCode(), strings.TrimSpace(resp.body.String()))
	}

	return nil
}

func (c storeClient) send(
	ctx context.Context,
	method, target, contentType string,
	body []byte,
) (*memoryResponse, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	return serveInMemory(c.h, req), nil
}

func (c storeClient) manifestPath(ref string) string {
	return "/v2/" + c.repo + "/manifests/" + ref
}
