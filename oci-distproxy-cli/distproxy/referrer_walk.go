package distproxy

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// storeReferrers returns the digests of the referrer manifests of ref in the
// stored repository repo that h serves, in the order to copy them, each
// once. ref is a tag or a digest.
//
// The walk visits the manifest of ref, every child manifest of an index and
// every referrer found, recursively, so that referrers of referrers and
// referrers of each platform manifest are found too. The children of an index
// are not in the result: a copy of the index copies them. A referrer comes
// before its own referrers, so the subject of each referrer is copied first.
//
// The server of a session always implements the referrers API, so a 404
// from it is an error like any other status but 200.
func storeReferrers(
	ctx context.Context,
	h http.Handler,
	repo, ref string,
) ([]ocidigest.Digest, error) {
	w := &referrerWalk{
		h:       h,
		repo:    repo,
		visited: map[ocidigest.Digest]bool{},
	}

	d, body, err := w.manifest(ctx, ref)
	if err != nil {
		return nil, err
	}

	if err := w.visit(ctx, d, body); err != nil {
		return nil, err
	}

	return w.found, nil
}

// The manifest media types of docker image manifest v2 schema 2. A copy by
// skopeo keeps them, so a stored image may use them.
const (
	mediaTypeDockerManifest     = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerManifestList = "application/vnd.docker.distribution.manifest.list.v2+json"
)

// manifestAccept accepts every manifest media type, because the registry
// answers 404 for a manifest whose media type the client does not accept.
var manifestAccept = strings.Join([]string{
	ocispec.MediaTypeImageIndex,
	ocispec.MediaTypeImageManifest,
	mediaTypeDockerManifestList,
	mediaTypeDockerManifest,
}, ", ")

type referrerWalk struct {
	h    http.Handler
	repo string
	// visited holds every manifest the walk has visited or is visiting.
	visited map[ocidigest.Digest]bool
	found   []ocidigest.Digest
}

func (w *referrerWalk) visit(ctx context.Context, d ocidigest.Digest, body []byte) error {
	if w.visited[d] {
		return nil
	}

	w.visited[d] = true

	children, err := indexChildren(body)
	if err != nil {
		return fmt.Errorf("manifest %s@%s: %w", w.repo, d, err)
	}

	for _, child := range children {
		if w.visited[child] {
			continue
		}

		_, childBody, err := w.manifest(ctx, child.String())
		if err != nil {
			return err
		}

		if err := w.visit(ctx, child, childBody); err != nil {
			return err
		}
	}

	referrers, err := w.referrers(ctx, d)
	if err != nil {
		return err
	}

	for _, r := range referrers {
		if w.visited[r] {
			continue
		}

		w.found = append(w.found, r)

		_, rBody, err := w.manifest(ctx, r.String())
		if err != nil {
			return err
		}

		if err := w.visit(ctx, r, rBody); err != nil {
			return err
		}
	}

	return nil
}

// manifest reads the manifest of ref and returns its digest and its body.
func (w *referrerWalk) manifest(ctx context.Context, ref string) (ocidigest.Digest, []byte, error) {
	resp, err := w.get(ctx, "/v2/"+w.repo+"/manifests/"+ref, manifestAccept)
	if err != nil {
		return "", nil, fmt.Errorf("manifest %s of %s: %w", ref, w.repo, err)
	}

	body := resp.body.Bytes()

	header := resp.Header().Get("Docker-Content-Digest")
	if header == "" {
		return ocidigest.FromBytes(body), body, nil
	}

	d, err := ocidigest.Parse(header)
	if err != nil {
		return "", nil, fmt.Errorf("manifest %s of %s: Docker-Content-Digest: %w", ref, w.repo, err)
	}

	return d, body, nil
}

// referrers lists the referrers of d.
func (w *referrerWalk) referrers(
	ctx context.Context,
	d ocidigest.Digest,
) ([]ocidigest.Digest, error) {
	descs, err := listReferrers(ctx, w.h, w.repo, d, "", 0)
	if err != nil {
		return nil, err
	}

	out := make([]ocidigest.Digest, 0, len(descs))
	for _, desc := range descs {
		out = append(out, desc.Digest)
	}

	return out, nil
}

// get sends GET target to h in process. A status but 200 is an error.
func (w *referrerWalk) get(ctx context.Context, target, accept string) (*memoryResponse, error) {
	return getInProcess(ctx, w.h, target, accept, 0)
}

// listReferrers returns the descriptors of the referrers of d in the stored
// repository repo that h serves, following the pages of the referrers API.
// A non-empty artifactType asks the server to filter by it. A limit above 0
// caps the bytes of each page, as getInProcess does.
func listReferrers(
	ctx context.Context,
	h http.Handler,
	repo string,
	d ocidigest.Digest,
	artifactType string,
	limit int64,
) ([]ocispec.Descriptor, error) {
	var out []ocispec.Descriptor

	target := "/v2/" + repo + "/referrers/" + d.String()
	if artifactType != "" {
		target += "?" + url.Values{"artifactType": {artifactType}}.Encode()
	}

	for target != "" {
		resp, err := getInProcess(ctx, h, target, ocispec.MediaTypeImageIndex, limit)
		if err != nil {
			return nil, fmt.Errorf("referrers of %s@%s: %w", repo, d, err)
		}

		var index ocispec.Index
		if err := json.Unmarshal(resp.body.Bytes(), &index); err != nil {
			return nil, fmt.Errorf("referrers of %s@%s: %w", repo, d, err)
		}

		for _, desc := range index.Manifests {
			if err := desc.Digest.Validate(); err != nil {
				return nil, fmt.Errorf("referrers of %s@%s: %w", repo, d, err)
			}

			out = append(out, desc)
		}

		next, err := nextLink(resp.Header())
		if err != nil {
			return nil, fmt.Errorf("referrers of %s@%s: %w", repo, d, err)
		}

		// A next page that names the page just read would repeat forever.
		if next == target {
			return nil, fmt.Errorf("referrers of %s@%s: page %s links to itself", repo, d, next)
		}

		target = next
	}

	return out, nil
}

// getInProcess sends GET target to h in process. A status but 200 is an
// error. A limit above 0 caps the body: a longer body is an error, and at
// most limit bytes of it are kept in memory. A limit of 0 keeps the whole
// body.
func getInProcess(
	ctx context.Context,
	h http.Handler,
	target, accept string,
	limit int64,
) (*memoryResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", accept)

	if limit <= 0 {
		return checkStatus(target, serveInMemory(h, req))
	}

	resp := &cappedResponse{limit: limit}
	h.ServeHTTP(resp, req)

	if resp.over {
		return nil, fmt.Errorf("GET %s: the store serves more than %d bytes", target, limit)
	}

	return checkStatus(target, &resp.memoryResponse)
}

// checkStatus returns resp, or an error when its status is not 200.
func checkStatus(target string, resp *memoryResponse) (*memoryResponse, error) {
	if status := resp.statusCode(); status != http.StatusOK {
		return nil, fmt.Errorf(
			"GET %s: status %d: %s", target, status, strings.TrimSpace(resp.body.String()),
		)
	}

	return resp, nil
}

// indexChildren returns the digests of the child manifests of body when body
// is an image index or a docker manifest list, and nothing otherwise. An
// OCI index may omit its media type; the manifests member tells it then.
func indexChildren(body []byte) ([]ocidigest.Digest, error) {
	var index ocispec.Index
	if err := json.Unmarshal(body, &index); err != nil {
		return nil, err
	}

	switch index.MediaType {
	case ocispec.MediaTypeImageIndex, mediaTypeDockerManifestList:
	case "":
		if index.Manifests == nil {
			return nil, nil
		}
	default:
		return nil, nil
	}

	children := make([]ocidigest.Digest, 0, len(index.Manifests))

	for _, desc := range index.Manifests {
		if err := desc.Digest.Validate(); err != nil {
			return nil, err
		}

		children = append(children, desc.Digest)
	}

	return children, nil
}

// nextLink returns the request target of the Link header with rel="next",
// or "" when header has none.
func nextLink(header http.Header) (string, error) {
	for _, value := range header.Values("Link") {
		for link := range strings.SplitSeq(value, ",") {
			target, params, ok := strings.Cut(link, ";")
			if !ok || !isNextRel(params) {
				continue
			}

			target = strings.TrimSpace(target)
			if !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
				return "", fmt.Errorf("malformed link header %q", value)
			}

			u, err := url.Parse(target[1 : len(target)-1])
			if err != nil {
				return "", fmt.Errorf("link header %q: %w", value, err)
			}

			// h is served in process, so only the path and the query of an
			// absolute link matter.
			if u.Path == "" {
				return "", fmt.Errorf("link header without a path: %q", value)
			}

			return u.RequestURI(), nil
		}
	}

	return "", nil
}

func isNextRel(params string) bool {
	for param := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "rel") &&
			strings.Trim(strings.TrimSpace(v), `"`) == "next" {
			return true
		}
	}

	return false
}
