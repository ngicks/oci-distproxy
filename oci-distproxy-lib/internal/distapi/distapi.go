// Package distapi holds the route matching, manifest body buffering and
// error replies shared by the handlers that sit in front of the registry's
// distribution API.
package distapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/distribution/distribution/v3/registry/api/errcode"
	"github.com/distribution/reference"
)

// RouteKind is the API route a request path names.
type RouteKind int

const (
	RouteOther RouteKind = iota
	RouteReferrers
	RouteManifest
)

// MaxManifestBytes mirrors the manifest payload limit of the registry's
// manifest handler, which is unexported. The registry rejects a larger body
// anyway, so handlers forward it unread past this bound.
const MaxManifestBytes = 4 << 20

// MatchRoute splits a /v2/<name>/<kind>/<last> path. The kind segment is the
// second to last one, so a repository name that contains a referrers or
// manifests segment resolves the same way the registry's greedy name pattern
// does.
func MatchRoute(urlPath string) (kind RouteKind, name, last string) {
	rest, ok := strings.CutPrefix(urlPath, "/v2/")
	if !ok {
		return RouteOther, "", ""
	}

	head, last, ok := strings.CutLast(rest, "/")
	if !ok {
		return RouteOther, "", ""
	}

	name, segment, ok := strings.CutLast(head, "/")
	if !ok || !anchoredNameRegexp.MatchString(name) {
		return RouteOther, "", ""
	}

	switch segment {
	case "referrers":
		return RouteReferrers, name, last
	case "manifests":
		return RouteManifest, name, last
	default:
		return RouteOther, "", ""
	}
}

// BufferManifest reads up to MaxManifestBytes of the body of r.
//
// The returned request replays the whole body to the next handler, including
// any unread rest. ok is false when the body failed to read or exceeds
// MaxManifestBytes. The caller then forwards replayed without inspecting body.
func BufferManifest(r *http.Request) (body []byte, replayed *http.Request, ok bool) {
	buf, err := io.ReadAll(io.LimitReader(r.Body, MaxManifestBytes+1))

	replayed = r.WithContext(r.Context())
	replayed.Body = replayBody{Reader: io.MultiReader(bytes.NewReader(buf), r.Body), Closer: r.Body}

	if err != nil || len(buf) > MaxManifestBytes {
		return nil, replayed, false
	}

	return buf, replayed, true
}

// ServeError answers with err in the OCI error envelope and the status the
// error code registers.
func ServeError(w http.ResponseWriter, err errcode.Error) {
	_ = errcode.ServeJSON(w, err)
}

// ServeErrorStatus answers with err in the OCI error envelope and status.
// It serves codes whose registered status does not fit the situation, such
// as DENIED for a conflict.
func ServeErrorStatus(w http.ResponseWriter, status int, err errcode.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errcode.Errors{err})
}

var anchoredNameRegexp = regexp.MustCompile(`^(?:` + reference.NameRegexp.String() + `)$`)

type replayBody struct {
	io.Reader
	io.Closer
}
