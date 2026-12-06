package registrytest

import (
	"bytes"
	"net/http"
	"strconv"
	"testing"
)

// PushBlobChunked uploads content to repo with a POST, one PATCH per chunk
// of at most chunkSize bytes, and a closing PUT without a body.
func PushBlobChunked(t testing.TB, baseUrl, repo string, content []byte, chunkSize int) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		baseUrl+"/v2/"+repo+"/blobs/uploads/",
		nil,
	)
	if err != nil {
		t.Fatalf("new upload request: %v", err)
	}

	resp, body := Do(t, req)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST upload %s: status %d, body %s", repo, resp.StatusCode, body)
	}

	location, err := resp.Location()
	if err != nil {
		t.Fatalf("POST upload %s: Location: %v", repo, err)
	}

	for start := 0; start < len(content); start += chunkSize {
		chunk := content[start:min(start+chunkSize, len(content))]

		req, err := http.NewRequestWithContext(
			t.Context(), http.MethodPatch, location.String(), bytes.NewReader(chunk),
		)
		if err != nil {
			t.Fatalf("new upload patch request: %v", err)
		}

		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set(
			"Content-Range",
			strconv.Itoa(start)+"-"+strconv.Itoa(start+len(chunk)-1),
		)

		resp, body := Do(t, req)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("PATCH upload %s at %d: status %d, body %s",
				repo, start, resp.StatusCode, body)
		}

		// The registry encodes the upload state in the query of each new
		// location.
		if location, err = resp.Location(); err != nil {
			t.Fatalf("PATCH upload %s: Location: %v", repo, err)
		}
	}

	req, err = http.NewRequestWithContext(
		t.Context(), http.MethodPut, withQuery(location, "digest", Digest(content)).String(), nil,
	)
	if err != nil {
		t.Fatalf("new upload put request: %v", err)
	}

	resp, body = Do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT upload %s in %s: status %d, body %s",
			Digest(content), repo, resp.StatusCode, body)
	}
}
