package writeonce

import (
	"fmt"
	"net/http"
	"regexp"

	"github.com/distribution/distribution/v3/registry/api/errcode"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/distapi"
)

// anchoredTagRegexp matches what the registry stores as a tag. A digest
// reference contains a colon, which the pattern excludes.
var anchoredTagRegexp = regexp.MustCompile(`^(?:` + reference.TagRegexp.String() + `)$`)

type handler struct {
	next http.Handler
	tags TagResolver
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		h.next.ServeHTTP(w, r)
		return
	}

	kind, repo, ref := distapi.MatchRoute(r.URL.Path)
	if kind != distapi.RouteManifest || !anchoredTagRegexp.MatchString(ref) {
		h.next.ServeHTTP(w, r)
		return
	}

	body, replayed, ok := distapi.BufferManifest(r)
	if !ok {
		h.next.ServeHTTP(w, replayed)
		return
	}

	current, found, err := h.tags.ResolveTag(r.Context(), repo, ref)
	if err != nil {
		// Forwarding without knowing the tag could let the registry move it.
		distapi.ServeError(w, errcode.ErrorCodeUnknown.WithDetail(
			fmt.Sprintf("write-once: resolve tag %s:%s: %v", repo, ref, err),
		))

		return
	}

	// The registry digests the exact body bytes with the canonical
	// algorithm, so the same computation predicts the digest it would store.
	if pushed := digest.FromBytes(body); found && current != pushed {
		distapi.ServeErrorStatus(w, http.StatusConflict, errcode.ErrorCodeDenied.WithMessage(
			fmt.Sprintf("write-once: tag %s points at %s, refusing %s", ref, current, pushed),
		))

		return
	}

	h.next.ServeHTTP(w, replayed)
}
