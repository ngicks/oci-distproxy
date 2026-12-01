// Package referrers adds the OCI distribution-spec referrers API in front of
// a registry handler that has none.
package referrers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/distribution/distribution/v3/registry/api/errcode"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/distapi"
)

// Index records which manifests of a repository refer to a subject digest.
//
// Every method is idempotent. Adding an existing entry or removing a missing
// one succeeds.
type Index interface {
	AddReferrer(ctx context.Context, repo string, subject, referrer digest.Digest) error
	RemoveReferrer(ctx context.Context, repo string, subject, referrer digest.Digest) error
	Referrers(ctx context.Context, repo string, subject digest.Digest) ([]digest.Digest, error)
}

// ManifestReader reads a manifest of a repository by digest.
//
// ReadManifest returns an error matching fs.ErrNotExist when the repository
// does not hold the manifest.
type ManifestReader interface {
	ReadManifest(
		ctx context.Context,
		repo string,
		dgst digest.Digest,
	) (mediaType string, body []byte, err error)
}

// NewHandler returns a handler that serves GET /v2/<name>/referrers/<digest>
// from index and passes every other request to next.
//
// Manifest PUT and DELETE requests still go to next. The handler watches
// their outcome to keep index in step with the manifests that carry a
// subject field, and it answers a successful PUT of such a manifest with the
// OCI-Subject header.
func NewHandler(next http.Handler, index Index, manifests ManifestReader) http.Handler {
	return &handler{next: next, index: index, manifests: manifests}
}

const (
	mediaTypeImageIndex = "application/vnd.oci.image.index.v1+json"

	headerSubject        = "OCI-Subject"
	headerFiltersApplied = "OCI-Filters-Applied"
	headerContentDigest  = "Docker-Content-Digest"

	filterArtifactType = "artifactType"
)

type handler struct {
	next      http.Handler
	index     Index
	manifests ManifestReader
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	kind, name, last := distapi.MatchRoute(r.URL.Path)

	switch kind {
	case distapi.RouteReferrers:
		h.serveReferrers(w, r, name, last)
	case distapi.RouteManifest:
		switch r.Method {
		case http.MethodPut:
			h.putManifest(w, r, name)
		case http.MethodDelete:
			h.deleteManifest(w, r, name, last)
		default:
			h.next.ServeHTTP(w, r)
		}
	default:
		h.next.ServeHTTP(w, r)
	}
}

func (h *handler) serveReferrers(w http.ResponseWriter, r *http.Request, repo, last string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		distapi.ServeError(
			w,
			errcode.ErrorCodeUnsupported.WithDetail("referrers API allows GET only"),
		)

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

	artifactType := r.URL.Query().Get(filterArtifactType)

	descs, err := h.listReferrers(r.Context(), repo, subject, artifactType)
	if err != nil {
		distapi.ServeError(w, errcode.ErrorCodeUnknown.WithDetail(err.Error()))
		return
	}

	body, err := json.Marshal(imageIndex{
		SchemaVersion: 2,
		MediaType:     mediaTypeImageIndex,
		Manifests:     descs,
	})
	if err != nil {
		distapi.ServeError(w, errcode.ErrorCodeUnknown.WithDetail(err.Error()))
		return
	}

	w.Header().Set("Content-Type", mediaTypeImageIndex)

	if artifactType != "" {
		w.Header().Set(headerFiltersApplied, filterArtifactType)
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (h *handler) listReferrers(
	ctx context.Context,
	repo string,
	subject digest.Digest,
	artifactType string,
) ([]descriptor, error) {
	dgsts, err := h.index.Referrers(ctx, repo, subject)
	if err != nil {
		return nil, fmt.Errorf("referrers: list %s@%s: %w", repo, subject, err)
	}

	descs := make([]descriptor, 0, len(dgsts))

	for _, dgst := range dgsts {
		mediaType, body, err := h.manifests.ReadManifest(ctx, repo, dgst)
		if err != nil {
			// The index outlives a manifest whose removal failed after the
			// registry deleted it, so a missing referrer is skipped.
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			return nil, fmt.Errorf(
				"referrers: read referrer %s of %s@%s: %w", dgst, repo, subject, err,
			)
		}

		var m manifestFields
		if err := json.Unmarshal(body, &m); err != nil || m.subjectDigest() != subject {
			continue
		}

		desc := m.describe(mediaType, dgst, int64(len(body)))
		if artifactType != "" && desc.ArtifactType != artifactType {
			continue
		}

		descs = append(descs, desc)
	}

	slices.SortFunc(descs, func(a, b descriptor) int {
		return strings.Compare(a.Digest.String(), b.Digest.String())
	})

	return descs, nil
}

func (h *handler) putManifest(w http.ResponseWriter, r *http.Request, repo string) {
	buf, replayed, ok := distapi.BufferManifest(r)
	if !ok {
		h.next.ServeHTTP(w, replayed)
		return
	}

	var m manifestFields
	if err := json.Unmarshal(buf, &m); err != nil || m.subjectDigest() == "" {
		h.next.ServeHTTP(w, replayed)
		return
	}

	subject := m.subjectDigest()
	ctx := r.Context()

	hooked := &statusHook{ResponseWriter: w}
	hooked.onFinal = func(code int) {
		if code != http.StatusCreated {
			return
		}

		referrer, err := digest.Parse(hooked.Header().Get(headerContentDigest))
		if err != nil {
			referrer = digest.FromBytes(buf)
		}

		// A failed add leaves OCI-Subject unset, which tells the client to
		// fall back to the referrers tag schema. The manifest is already
		// stored, so the status cannot report the failure.
		if h.index.AddReferrer(ctx, repo, subject, referrer) == nil {
			hooked.Header().Set(headerSubject, subject.String())
		}
	}

	h.next.ServeHTTP(hooked, replayed)
}

func (h *handler) deleteManifest(w http.ResponseWriter, r *http.Request, repo, last string) {
	// Deleting by tag only untags in the registry, and the manifest stays a
	// referrer of its subject.
	referrer, err := digest.Parse(last)
	if err != nil {
		h.next.ServeHTTP(w, r)
		return
	}

	_, body, err := h.manifests.ReadManifest(r.Context(), repo, referrer)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			h.next.ServeHTTP(w, r)
			return
		}

		distapi.ServeError(w, errcode.ErrorCodeUnknown.WithDetail(
			fmt.Sprintf("referrers: read manifest %s@%s before delete: %v", repo, referrer, err),
		))

		return
	}

	var m manifestFields
	if err := json.Unmarshal(body, &m); err != nil || m.subjectDigest() == "" {
		h.next.ServeHTTP(w, r)
		return
	}

	subject := m.subjectDigest()
	ctx := r.Context()

	hooked := &statusHook{ResponseWriter: w}
	hooked.onFinal = func(code int) {
		if code != http.StatusAccepted {
			return
		}

		// A failed removal leaves an entry whose manifest is gone, and
		// listing skips such entries.
		_ = h.index.RemoveReferrer(ctx, repo, subject, referrer)
	}

	h.next.ServeHTTP(hooked, r)
}

// statusHook runs onFinal before the final status line goes out, so onFinal
// can still add response headers.
type statusHook struct {
	http.ResponseWriter
	onFinal     func(code int)
	wroteHeader bool
}

func (w *statusHook) WriteHeader(code int) {
	if !w.wroteHeader && code >= http.StatusOK {
		w.wroteHeader = true
		w.onFinal(code)
	}

	w.ResponseWriter.WriteHeader(code)
}

func (w *statusHook) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}

	return w.ResponseWriter.Write(b)
}

func (w *statusHook) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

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
