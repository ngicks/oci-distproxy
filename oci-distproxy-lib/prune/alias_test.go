package prune_test

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

// TestPlanRefusesAliasDigest checks a layer that a manifest names by a
// sha512 digest. The pool keeps it under its sha256 digest only, so NewPlan
// fails and lists nothing.
func TestPlanRefusesAliasDigest(t *testing.T) {
	for _, lc := range layoutCases {
		t.Run(string(lc.layout), func(t *testing.T) {
			dir := t.TempDir()
			baseUrl, stop := startServer(t, dir, lc.layout, false)

			config := []byte(`{"architecture":"amd64","os":"linux"}`)
			layer := []byte("layer pushed by its sha512 digest")
			sum := sha512.Sum512(layer)
			layerDigest := "sha512:" + hex.EncodeToString(sum[:])

			registrytest.PushBlob(t, baseUrl, ubuntu, config)
			pushBlobAs(t, baseUrl, ubuntu, layerDigest, layer)

			manifest := fmt.Appendf(
				nil,
				`{"schemaVersion":2,"mediaType":%q,`+
					`"config":{"mediaType":%q,"digest":%q,"size":%d},`+
					`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
				registrytest.MediaTypeImageManifest,
				"application/vnd.oci.image.config.v1+json",
				registrytest.Digest(config),
				len(config),
				"application/vnd.oci.image.layer.v1.tar",
				layerDigest,
				len(layer),
			)
			registrytest.PushManifest(
				t, baseUrl, ubuntu, "alias", registrytest.MediaTypeImageManifest, manifest,
			)

			stop()

			plan, err := prune.NewPlan(t.Context(), newDriver(t, dir), lc.layout)
			if err == nil || !strings.Contains(err.Error(), layerDigest) {
				t.Errorf("NewPlan = %+v, %v, want an error naming %s", plan, err, layerDigest)
			}
		})
	}
}

// pushBlobAs uploads content with a monolithic POST then PUT upload that
// names it by dgst.
func pushBlobAs(t *testing.T, baseUrl, repo, dgst string, content []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, baseUrl+"/v2/"+repo+"/blobs/uploads/", nil,
	)
	if err != nil {
		t.Fatalf("new upload request: %v", err)
	}

	resp, body := registrytest.Do(t, req)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST upload: status %d, body %s", resp.StatusCode, body)
	}

	location, err := resp.Location()
	if err != nil {
		t.Fatalf("POST upload: Location: %v", err)
	}

	q := location.Query()
	q.Set("digest", dgst)

	putUrl := *location
	putUrl.RawQuery = q.Encode()

	req, err = http.NewRequestWithContext(
		t.Context(), http.MethodPut, (&putUrl).String(), bytes.NewReader(content),
	)
	if err != nil {
		t.Fatalf("new blob put request: %v", err)
	}

	req.Header.Set("Content-Type", "application/octet-stream")

	resp, body = registrytest.Do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT blob %s: status %d, body %s", dgst, resp.StatusCode, body)
	}
}
