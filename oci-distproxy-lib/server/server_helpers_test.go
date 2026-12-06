package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

func startServer(t *testing.T, dir string) string {
	t.Helper()

	return startServerWith(t, newConfig(t, dir))
}

func startServerWith(t *testing.T, cfg server.Config) string {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())

	running, err := server.Start(ctx, cfg, "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() {
		cancel()

		if err := running.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
	})

	return "http://" + running.Addr().String()
}

// newConfig serves the referrers API from the same driver the registry
// stores through.
func newConfig(t *testing.T, dir string) server.Config {
	t.Helper()

	return newConfigOn(newDriver(t, dir))
}

func newConfigOn(driver storagedriver.StorageDriver) server.Config {
	store := registrylayout.New(driver)

	return server.Config{Driver: driver, Index: store, Manifests: store}
}

func newDriver(t *testing.T, dir string) *vrootdriver.Driver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}

func putManifest(
	t *testing.T,
	baseUrl, repo, reference string,
	manifest []byte,
) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		baseUrl+"/v2/"+repo+"/manifests/"+reference,
		bytes.NewReader(manifest),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", registrytest.MediaTypeImageManifest)

	return registrytest.Do(t, req)
}

func getReferrers(t *testing.T, baseUrl, repo, dgst string) []referrerJson {
	t.Helper()

	resp, body := registrytest.GetReferrers(t, baseUrl, repo, dgst, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET referrers %s@%s: status %d, body %s", repo, dgst, resp.StatusCode, body)
	}

	var idx referrersJson
	if err := json.Unmarshal(body, &idx); err != nil {
		t.Fatalf("decode referrers %s: %v", body, err)
	}

	return idx.Manifests
}

type referrersJson struct {
	Manifests []referrerJson `json:"manifests"`
}

type referrerJson struct {
	MediaType    string            `json:"mediaType"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType"`
	Annotations  map[string]string `json:"annotations"`
}

type catalogJson struct {
	Repositories []string `json:"repositories"`
}

func encoded(dgst string) string {
	_, hex, _ := strings.Cut(dgst, ":")
	return hex
}

func get(t *testing.T, u string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	return registrytest.Do(t, req)
}
