package registrytest

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"net/http"
	"net/url"
	"testing"
)

// Sha512Digest returns the sha512 digest string of b.
func Sha512Digest(b []byte) string {
	sum := sha512.Sum512(b)
	return "sha512:" + hex.EncodeToString(sum[:])
}

// PushBlobAs uploads content to repo with a monolithic POST then PUT upload
// that names it by dgst, which may be of any algorithm the registry knows.
func PushBlobAs(t testing.TB, baseUrl, repo, dgst string, content []byte) {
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

	req, err = http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		withQuery(location, "digest", dgst).String(),
		bytes.NewReader(content),
	)
	if err != nil {
		t.Fatalf("new blob put request: %v", err)
	}

	req.Header.Set("Content-Type", "application/octet-stream")

	resp, body = Do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT blob %s in %s: status %d, body %s", dgst, repo, resp.StatusCode, body)
	}
}

// MountBlob asks the registry to mount the blob dgst of the repository from
// into repo. The registry answers 201 for a mount and 202 when it opens an
// upload instead.
func MountBlob(t testing.TB, baseUrl, repo, from, dgst string) *http.Response {
	t.Helper()

	q := url.Values{"mount": {dgst}, "from": {from}}

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		baseUrl+"/v2/"+repo+"/blobs/uploads/?"+q.Encode(),
		nil,
	)
	if err != nil {
		t.Fatalf("new mount request: %v", err)
	}

	resp, _ := Do(t, req)

	return resp
}
