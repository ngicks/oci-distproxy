package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

func TestServerWriteOnceConcurrentFirstPush(t *testing.T) {
	forEachKind(t, registryKinds, testServerWriteOnceConcurrentFirstPush)
}

func testServerWriteOnceConcurrentFirstPush(t *testing.T, st testStore) {
	const (
		repo    = "docker.io/library/ubuntu"
		tag     = "v1"
		pushers = 16
	)

	baseUrl := startServerWith(t, newWriteOnceConfigOn(st.inner(t)))

	imgs := make([]registrytest.Image, pushers)
	for i := range imgs {
		imgs[i] = registrytest.NewImage(t, fmt.Sprintf("concurrent-%d", i))
		registrytest.PushBlob(t, baseUrl, repo, imgs[i].Config)
		registrytest.PushBlob(t, baseUrl, repo, imgs[i].Layer)
	}

	results := make([]putResult, pushers)

	var group errgroup.Group

	for i, img := range imgs {
		group.Go(func() error {
			res, err := putManifestConcurrently(t, baseUrl, repo, tag, img.Manifest)
			results[i] = res

			return err
		})
	}

	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}

	winner := -1

	for i, res := range results {
		if res.status == http.StatusCreated {
			if winner >= 0 {
				t.Errorf("pushes %d and %d both got 201", winner, i)
			}

			winner = i
		}
	}

	if winner < 0 {
		t.Fatalf("no push got 201: %+v", results)
	}

	files := st.files(t)

	for i, res := range results {
		if i == winner {
			continue
		}

		assertConflict(t, res, tag, imgs[winner].ManifestDigest, imgs[i].ManifestDigest)

		// The registry never sees a rejected manifest, so it stores no
		// revision of it.
		if p := revisionLink(repo, imgs[i].ManifestDigest); files[p] != nil {
			t.Errorf("revision link of push %d exists: %s", i, p)
		}
	}

	assertTag(t, baseUrl, repo, tag, imgs[winner].ManifestDigest)
}

type putResult struct {
	status int
	body   []byte
}

func assertConflict(t *testing.T, res putResult, tag, winner, pushed string) {
	t.Helper()

	if res.status != http.StatusConflict {
		t.Errorf("status %d, want 409, body %s", res.status, res.body)
		return
	}

	var errs errorsJson
	if err := json.Unmarshal(res.body, &errs); err != nil || len(errs.Errors) != 1 {
		t.Errorf("error body %s: %v", res.body, err)
		return
	}

	if e := errs.Errors[0]; e.Code != "DENIED" || !strings.Contains(e.Message, "tag "+tag+" ") ||
		!strings.Contains(e.Message, winner) || !strings.Contains(e.Message, pushed) {
		t.Errorf("error %+v, want DENIED naming %s, %s and %s", e, tag, winner, pushed)
	}
}

// putManifestConcurrently returns its failures instead of failing t, because
// it runs off the test goroutine.
func putManifestConcurrently(
	t *testing.T,
	baseUrl, repo, reference string,
	manifest []byte,
) (putResult, error) {
	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		baseUrl+"/v2/"+repo+"/manifests/"+reference,
		bytes.NewReader(manifest),
	)
	if err != nil {
		return putResult{}, fmt.Errorf("new request: %w", err)
	}

	req.Header.Set("Content-Type", registrytest.MediaTypeImageManifest)

	resp, err := concurrentClient.Do(req)
	if err != nil {
		return putResult{}, fmt.Errorf("PUT %s: %w", req.URL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return putResult{}, fmt.Errorf("PUT %s: read body: %w", req.URL, err)
	}

	return putResult{status: resp.StatusCode, body: body}, nil
}

var concurrentClient = &http.Client{Timeout: time.Minute}
