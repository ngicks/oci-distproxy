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
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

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
// error matching fs.ErrNotExist when the repository does not hold it, and an
// error matching ErrManifestTooLarge for a manifest larger than maxSize
// bytes. It reads no more than maxSize+1 bytes of a manifest.
type ManifestReader interface {
	ReadManifestLimited(
		ctx context.Context,
		repo string,
		dgst digest.Digest,
		maxSize int64,
	) ([]byte, error)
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
// A client fails the pull on every status but 200. An unknown repository
// therefore gets 200 with an empty list. An unknown manifest and a manifest
// without signatures get the same.
//
// The handler skips some referrers and logs each skip to logger at warn
// level. It skips a referrer manifest above MaxManifestSize bytes. It skips
// a referrer manifest that is no JSON object. It skips a signature artifact
// that is broken or whose blob does not read. It skips a referrer of another
// artifact type without a log entry. The client rejects the image when no
// signature it trusts is left.
//
// MaxSignatures bounds the well-formed signature artifacts of the manifest.
// A well-formed signature artifact names ArtifactType and names the manifest
// as its subject. It has one layer of LayerMediaType, and the layer declares
// at most MaxSignatureSize bytes. Other referrers do not count. A
// well-formed artifact whose blob does not read counts. The handler stops at
// the first artifact above the bound. A store error and more than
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

// artifact is a well-formed signature artifact.
type artifact struct {
	dgst  digest.Digest
	layer ocispec.Descriptor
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

// matchRoute splits /extensions/v2/<name>/signatures/<last>. It does not
// validate the name. serveSignatures validates it and answers 400 for an
// invalid name. A 404 would hide the invalid name. The segment signatures is
// the second to last one, as in the routes of the registry.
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
		content, err := h.content(ctx, repo, a)
		if err != nil {
			h.leftOut(ctx, repo, subject, a.dgst, err)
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

// artifacts returns the well-formed signature artifacts among the referrers
// of subject, sorted by digest.
//
// A referrer whose manifest is gone is skipped without a log entry. The
// index outlives a manifest when its removal failed after the registry
// deleted the manifest.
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
		body, err := h.manifests.ReadManifestLimited(ctx, repo, dgst, MaxManifestSize)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.Is(err, ErrManifestTooLarge):
			h.skipped(ctx, repo, subject, dgst, err)
			continue
		case err != nil:
			return nil, fmt.Errorf(
				"simplesigning: read referrer %s of %s@%s: %w", dgst, repo, subject, err,
			)
		}

		var head artifactHead
		if err := json.Unmarshal(body, &head); err != nil {
			h.skipped(ctx, repo, subject, dgst, err)
			continue
		}

		if head.ArtifactType != ArtifactType {
			continue
		}

		layer, err := signatureArtifact(dgst, body, subject)
		if err != nil {
			h.leftOut(ctx, repo, subject, dgst, err)
			continue
		}

		if len(arts) == MaxSignatures {
			return nil, fmt.Errorf(
				"simplesigning: %s@%s has more than %d signature artifacts",
				repo, subject, MaxSignatures,
			)
		}

		arts = append(arts, artifact{dgst: dgst, layer: layer})
	}

	slices.SortFunc(arts, func(a, b artifact) int {
		return strings.Compare(a.dgst.String(), b.dgst.String())
	})

	return arts, nil
}

// signatureArtifact checks that body, the manifest dgst, is a well-formed
// signature artifact of subject, and returns the descriptor of its
// signature blob.
func signatureArtifact(
	dgst digest.Digest,
	body []byte,
	subject digest.Digest,
) (ocispec.Descriptor, error) {
	if len(dgst.Encoded()) < nameHexLen {
		return ocispec.Descriptor{}, fmt.Errorf("digest %s is too short to name a signature", dgst)
	}

	layer, err := SignatureLayer(body, subject)
	if err != nil {
		return ocispec.Descriptor{}, err
	}

	if layer.Size < 0 || layer.Size > MaxSignatureSize {
		return ocispec.Descriptor{}, fmt.Errorf(
			"signature blob %s: size %d is outside 0 to %d bytes",
			layer.Digest, layer.Size, MaxSignatureSize,
		)
	}

	return layer, nil
}

// content returns the bytes of the signature blob of a.
func (h *handler) content(ctx context.Context, repo string, a artifact) ([]byte, error) {
	content, err := h.blobs.ReadBlob(ctx, repo, a.layer.Digest, MaxSignatureSize)
	if err != nil {
		return nil, fmt.Errorf("signature blob %s: %w", a.layer.Digest, err)
	}

	if int64(len(content)) != a.layer.Size ||
		a.layer.Digest.Algorithm().FromBytes(content) != a.layer.Digest {
		return nil, fmt.Errorf("signature blob %s: %d bytes that do not match the descriptor",
			a.layer.Digest, len(content))
	}

	return content, nil
}

// skipped logs a referrer that the handler cannot read as a manifest.
func (h *handler) skipped(
	ctx context.Context,
	repo string,
	subject, referrer digest.Digest,
	err error,
) {
	h.logger.WarnContext(ctx, "simplesigning: referrer skipped",
		slog.String("repository", repo),
		slog.String("subject", subject.String()),
		slog.String("referrer", referrer.String()),
		slog.Any("err", err),
	)
}

// leftOut logs a signature artifact that the handler does not serve.
func (h *handler) leftOut(
	ctx context.Context,
	repo string,
	subject, artifact digest.Digest,
	err error,
) {
	h.logger.WarnContext(ctx, "simplesigning: signature artifact left out",
		slog.String("repository", repo),
		slog.String("subject", subject.String()),
		slog.String("artifact", artifact.String()),
		slog.Any("err", err),
	)
}
