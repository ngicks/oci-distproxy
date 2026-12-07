package simplesigning

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/distribution/distribution/v3/registry/api/errcode"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/distapi"
)

// HeaderSupportsSignatures is the response header of GET /v2/ that tells a
// client of containers/image to read signatures through the extension.
const HeaderSupportsSignatures = "X-Registry-Supports-Signatures"

// ReferrerLister lists the manifests of a repository that refer to subject.
// An unknown repository or subject has none, or returns an error matching
// fs.ErrNotExist.
type ReferrerLister interface {
	Referrers(ctx context.Context, repo string, subject digest.Digest) ([]digest.Digest, error)
}

// ManifestReader reads a manifest of a repository by digest. It returns an
// error matching fs.ErrNotExist when the repository does not hold it.
type ManifestReader interface {
	ReadManifest(
		ctx context.Context,
		repo string,
		dgst digest.Digest,
	) (mediaType string, body []byte, err error)
}

// BlobReader reads a blob of a repository by digest, and fails for a blob
// larger than maxSize bytes.
type BlobReader interface {
	ReadBlob(ctx context.Context, repo string, dgst digest.Digest, maxSize int64) ([]byte, error)
}

// NewHandler returns a handler that serves the read side of the registry
// signatures extension and passes every other request to next.
//
// It answers GET and HEAD of /extensions/v2/<name>/signatures/<digest> with
// the signatures of the signature artifacts among the referrers of the
// manifest, and adds HeaderSupportsSignatures to the response of GET and
// HEAD /v2/. Other methods on the extension path get 405.
//
// A client fails the pull on every status but 200, so an unknown repository,
// an unknown manifest and a manifest without signatures all get 200 with an
// empty list. A signature artifact that is broken or whose blob does not
// read is left out and logged to logger at warn level. The client rejects
// the image when no signature it trusts is left. A store error and more than
// MaxSignatures signature artifacts get 500. A nil logger discards.
func NewHandler(
	next http.Handler,
	referrers ReferrerLister,
	manifests ManifestReader,
	blobs BlobReader,
	logger *slog.Logger,
) http.Handler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &handler{
		next:      next,
		referrers: referrers,
		manifests: manifests,
		blobs:     blobs,
		logger:    logger,
	}
}

// signatureList is the response body of the extension.
type signatureList struct {
	Signatures []signature `json:"signatures"`
}

// signature is one entry of signatureList. Content marshals as standard
// base64.
type signature struct {
	SchemaVersion int    `json:"schemaVersion"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Content       []byte `json:"content"`
}

// artifactHead holds the field of a referrer that tells a signature
// artifact. Other fields are ignored.
type artifactHead struct {
	ArtifactType string `json:"artifactType"`
}

// artifact is a referrer that names ArtifactType.
type artifact struct {
	dgst digest.Digest
	body []byte
}

const (
	extensionPrefix   = "/extensions/v2/"
	signaturesSegment = "signatures"

	// signatureSchemaVersion and signatureType are what containers/image
	// keeps. It drops entries of any other version or type.
	signatureSchemaVersion = 2
	signatureType          = "atomic"

	// nameHexLen is the length of the suffix of an entry name.
	// containers/image wants <digest>@<32 hex characters>, unique per
	// signature.
	nameHexLen = 32
)

type handler struct {
	next      http.Handler
	referrers ReferrerLister
	manifests ManifestReader
	blobs     BlobReader
	logger    *slog.Logger
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v2/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		w.Header().Set(HeaderSupportsSignatures, "1")
	}

	name, last, ok := matchRoute(r.URL.Path)
	if !ok {
		h.next.ServeHTTP(w, r)
		return
	}

	h.serveSignatures(w, r, name, last)
}

// matchRoute splits /extensions/v2/<name>/signatures/<last>. The name is not
// validated, so that an invalid name gets 400 rather than 404. The segment is
// the second to last one, as for the routes of the registry.
func matchRoute(urlPath string) (name, last string, ok bool) {
	rest, ok := strings.CutPrefix(urlPath, extensionPrefix)
	if !ok {
		return "", "", false
	}

	head, last, ok := strings.CutLast(rest, "/")
	if !ok {
		return "", "", false
	}

	name, segment, ok := strings.CutLast(head, "/")
	if !ok || segment != signaturesSegment || name == "" {
		return "", "", false
	}

	return name, last, true
}

func (h *handler) serveSignatures(w http.ResponseWriter, r *http.Request, repo, last string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		distapi.ServeError(w, errcode.ErrorCodeUnsupported.WithDetail(
			"the signatures extension allows GET and HEAD only",
		))

		return
	}

	if _, err := reference.WithName(repo); err != nil {
		distapi.ServeError(w, errcode.ErrorCodeNameInvalid.WithDetail(err.Error()))
		return
	}

	subject, err := digest.Parse(last)
	if err != nil {
		distapi.ServeError(w, errcode.ErrorCodeDigestInvalid.WithDetail(err.Error()))
		return
	}

	sigs, err := h.signatures(r.Context(), repo, subject)
	if err != nil {
		distapi.ServeError(w, errcode.ErrorCodeUnknown.WithDetail(err.Error()))
		return
	}

	body, err := json.Marshal(signatureList{Signatures: sigs})
	if err != nil {
		distapi.ServeError(w, errcode.ErrorCodeUnknown.WithDetail(err.Error()))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// signatures returns the signatures of subject in repo, ordered by the
// digest of their artifacts.
func (h *handler) signatures(
	ctx context.Context,
	repo string,
	subject digest.Digest,
) ([]signature, error) {
	arts, err := h.artifacts(ctx, repo, subject)
	if err != nil {
		return nil, err
	}

	sigs := make([]signature, 0, len(arts))

	for _, a := range arts {
		content, err := h.content(ctx, repo, subject, a)
		if err != nil {
			h.logger.WarnContext(ctx, "simplesigning: signature artifact left out",
				slog.String("repository", repo),
				slog.String("subject", subject.String()),
				slog.String("artifact", a.dgst.String()),
				slog.Any("err", err),
			)

			continue
		}

		sigs = append(sigs, signature{
			SchemaVersion: signatureSchemaVersion,
			Name:          subject.String() + "@" + a.dgst.Encoded()[:nameHexLen],
			Type:          signatureType,
			Content:       content,
		})
	}

	return sigs, nil
}

// artifacts returns the referrers of subject that name ArtifactType, sorted
// by digest. A referrer whose manifest is gone is skipped, because the index
// outlives a manifest whose removal failed after the registry deleted it.
func (h *handler) artifacts(
	ctx context.Context,
	repo string,
	subject digest.Digest,
) ([]artifact, error) {
	dgsts, err := h.referrers.Referrers(ctx, repo, subject)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}

		return nil, fmt.Errorf("simplesigning: list referrers of %s@%s: %w", repo, subject, err)
	}

	var arts []artifact

	for _, dgst := range dgsts {
		_, body, err := h.manifests.ReadManifest(ctx, repo, dgst)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			return nil, fmt.Errorf(
				"simplesigning: read referrer %s of %s@%s: %w", dgst, repo, subject, err,
			)
		}

		var head artifactHead
		if len(body) > MaxManifestSize || json.Unmarshal(body, &head) != nil ||
			head.ArtifactType != ArtifactType {
			continue
		}

		arts = append(arts, artifact{dgst: dgst, body: body})
	}

	if len(arts) > MaxSignatures {
		return nil, fmt.Errorf(
			"simplesigning: %s@%s has %d signature artifacts, more than %d",
			repo, subject, len(arts), MaxSignatures,
		)
	}

	slices.SortFunc(arts, func(a, b artifact) int {
		return strings.Compare(a.dgst.String(), b.dgst.String())
	})

	return arts, nil
}

// content checks that a is a signature artifact of subject and returns the
// bytes of its signature blob.
func (h *handler) content(
	ctx context.Context,
	repo string,
	subject digest.Digest,
	a artifact,
) ([]byte, error) {
	if len(a.dgst.Encoded()) < nameHexLen {
		return nil, fmt.Errorf("digest %s is too short to name a signature", a.dgst)
	}

	layer, err := SignatureLayer(a.body, subject)
	if err != nil {
		return nil, err
	}

	if layer.Size < 0 || layer.Size > MaxSignatureSize {
		return nil, fmt.Errorf("signature blob %s: size %d is outside 0 to %d bytes",
			layer.Digest, layer.Size, MaxSignatureSize)
	}

	content, err := h.blobs.ReadBlob(ctx, repo, layer.Digest, MaxSignatureSize)
	if err != nil {
		return nil, fmt.Errorf("signature blob %s: %w", layer.Digest, err)
	}

	if int64(len(content)) != layer.Size ||
		layer.Digest.Algorithm().FromBytes(content) != layer.Digest {
		return nil, fmt.Errorf("signature blob %s: %d bytes that do not match the descriptor",
			layer.Digest, len(content))
	}

	return content, nil
}
