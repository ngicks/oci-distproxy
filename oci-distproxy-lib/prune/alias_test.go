package prune_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

// TestPlanPrunesSha256TwinOfAliasDigest checks a layer uploaded and named by
// its sha512 digest. The pool holds it under both digests, and only the
// sha512 file is reachable. The plan lists the sha256 twin, and the image
// pulls completely without it.
func TestPlanPrunesSha256TwinOfAliasDigest(t *testing.T) {
	for _, lc := range layoutCases {
		t.Run(string(lc.layout), func(t *testing.T) {
			dir := t.TempDir()
			baseUrl, stop := startServer(t, dir, lc.layout, false)
			a := pushAliasImage(t, baseUrl)

			stop()

			temp := lc.blobPath(a.layerSha512) + tempSuffix
			writeFile(t, dir, temp, a.layer[:4])

			inner := newDriver(t, dir)

			plan, err := prune.NewPlan(t.Context(), inner, lc.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			wantBlobs := []prune.Item{item(lc.blobPath(a.layerSha256), a.layer)}
			if !reflect.DeepEqual(plan.Blobs, wantBlobs) {
				t.Errorf("Blobs = %v, want %v", plan.Blobs, wantBlobs)
			}

			if want := []prune.Item{item(temp, a.layer[:4])}; !reflect.DeepEqual(
				plan.Temporary, want,
			) {
				t.Errorf("Temporary = %v, want %v", plan.Temporary, want)
			}

			if err := prune.Apply(t.Context(), inner, plan); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			baseUrl, _ = startServer(t, dir, lc.layout, false)

			resp, body := registrytest.GetManifest(t, baseUrl, ubuntu, "alias")
			if resp.StatusCode != http.StatusOK || !bytes.Equal(body, a.manifest) {
				t.Errorf("GET manifest after Apply: status %d, body %s", resp.StatusCode, body)
			}

			for dgst, want := range map[string][]byte{
				registrytest.Digest(a.config): a.config,
				a.layerSha512:                 a.layer,
			} {
				resp, body := registrytest.GetBlob(t, baseUrl, ubuntu, dgst)
				if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) {
					t.Errorf("GET blob %s after Apply: status %d", dgst, resp.StatusCode)
				}
			}

			if resp := registrytest.HeadBlob(t, baseUrl, ubuntu, a.layerSha256); resp.StatusCode !=
				http.StatusNotFound {
				t.Errorf("HEAD %s after Apply: status %d, want 404", a.layerSha256, resp.StatusCode)
			}
		})
	}
}

// TestPlanRefusesMissingAliasDigest checks a store that an earlier version
// wrote: it kept the sha512 digest of an upload in memory only, so the pool
// holds the layer under its sha256 digest alone. Pruning would remove the
// layer the manifest names, so NewPlan fails and tells to push again, which
// mends the store.
func TestPlanRefusesMissingAliasDigest(t *testing.T) {
	for _, lc := range layoutCases {
		t.Run(string(lc.layout), func(t *testing.T) {
			dir := t.TempDir()
			baseUrl, stop := startServer(t, dir, lc.layout, false)
			a := pushAliasImage(t, baseUrl)

			stop()

			if err := os.Remove(filepath.Join(dir, lc.blobPath(a.layerSha512))); err != nil {
				t.Fatalf("remove the sha512 pool file: %v", err)
			}

			plan, err := prune.NewPlan(t.Context(), newDriver(t, dir), lc.layout)
			if err == nil || !strings.Contains(err.Error(), a.layerSha512) ||
				!strings.Contains(err.Error(), "push") {
				t.Errorf("NewPlan = %+v, %v, want an error naming %s and a push", plan, err,
					a.layerSha512)
			}

			baseUrl, stop = startServer(t, dir, lc.layout, true)
			registrytest.PushBlobAs(t, baseUrl, ubuntu, a.layerSha512, a.layer)
			stop()

			if _, err := prune.NewPlan(t.Context(), newDriver(t, dir), lc.layout); err != nil {
				t.Errorf("NewPlan after the push again: %v", err)
			}
		})
	}
}

// aliasImage is an image whose layer is uploaded and named by its sha512
// digest.
type aliasImage struct {
	config, layer, manifest  []byte
	layerSha256, layerSha512 string
}

func pushAliasImage(t *testing.T, baseUrl string) aliasImage {
	t.Helper()

	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	layer := []byte("layer pushed by its sha512 digest")
	layerSha512 := registrytest.Sha512Digest(layer)

	registrytest.PushBlob(t, baseUrl, ubuntu, config)
	registrytest.PushBlobAs(t, baseUrl, ubuntu, layerSha512, layer)

	manifest := fmt.Appendf(
		nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":%q,"digest":%q,"size":%d},`+
			`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
		registrytest.MediaTypeImageManifest,
		registrytest.MediaTypeImageConfig, registrytest.Digest(config), len(config),
		registrytest.MediaTypeImageLayer, layerSha512, len(layer),
	)
	registrytest.PushManifest(
		t, baseUrl, ubuntu, "alias", registrytest.MediaTypeImageManifest, manifest,
	)

	return aliasImage{
		config:      config,
		layer:       layer,
		manifest:    manifest,
		layerSha256: registrytest.Digest(layer),
		layerSha512: layerSha512,
	}
}
