package distproxy

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// getJson sends GET path?query to h in process and decodes a 200 response
// into v. It returns the status and the headers of the response. A status
// in tolerated returns without decoding and without error. Any other status
// than 200 is an error.
//
// The binary does not use httptest.ResponseRecorder. net/http/httptest is a
// test helper package, and its init function registers the -httptest.serve
// flag when the arguments of the process name it.
func getJson(
	ctx context.Context,
	h http.Handler,
	path string,
	query url.Values,
	v any,
	tolerated ...int,
) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path+"?"+query.Encode(), nil)
	if err != nil {
		return 0, nil, err
	}

	resp := serveInMemory(h, req)

	status := resp.statusCode()

	if slices.Contains(tolerated, status) {
		return status, resp.Header(), nil
	}

	if status != http.StatusOK {
		return status, resp.Header(), fmt.Errorf(
			"GET %s: status %d: %s", path, status, strings.TrimSpace(resp.body.String()),
		)
	}

	if err := json.Unmarshal(resp.body.Bytes(), v); err != nil {
		return status, resp.Header(), fmt.Errorf("GET %s: %w", path, err)
	}

	return status, resp.Header(), nil
}

// serveInMemory sends req to h in process and returns the response.
func serveInMemory(h http.Handler, req *http.Request) *memoryResponse {
	var resp memoryResponse

	h.ServeHTTP(&resp, req)

	return &resp
}

// memoryResponse is an http.ResponseWriter that keeps the response in memory.
type memoryResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *memoryResponse) Header() http.Header {
	if r.header == nil {
		r.header = make(http.Header)
	}

	return r.header
}

func (r *memoryResponse) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *memoryResponse) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)

	return r.body.Write(p)
}

// statusCode returns the status the handler wrote, 200 when it wrote none.
func (r *memoryResponse) statusCode() int {
	if r.status == 0 {
		return http.StatusOK
	}

	return r.status
}

// cappedResponse keeps at most limit bytes of the body. A longer body fails
// the write and sets over. The cap bounds the bytes this writer holds and
// hands to the reader. It does not bound what the handler builds before it
// writes, and the in-process registry builds a whole manifest or referrers
// page in memory first.
type cappedResponse struct {
	memoryResponse
	limit int64
	over  bool
}

func (r *cappedResponse) Write(p []byte) (int, error) {
	if int64(r.body.Len()+len(p)) > r.limit {
		r.over = true
		return 0, errResponseTooLarge
	}

	return r.memoryResponse.Write(p)
}

var errResponseTooLarge = errors.New("response body above the limit")
