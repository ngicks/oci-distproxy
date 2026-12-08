//go:build linux

package distproxy

import (
	"bytes"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

// The tests of this file set the credentials with t.Setenv, so none of them
// runs in parallel.

func TestServeS3Layouts(t *testing.T) {
	svc := startS3Service(t)
	svc.useCredentials(t, svc.accessKey, svc.secretKey)
	svc.newBucket(t, "images")

	for layout, markers := range map[string][]string{
		"flat":         {"refset.json"},
		"modified-oci": {"refs", "blobs"},
		"registry":     {"docker/registry/v2"},
	} {
		t.Run(layout, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store.S3 = svc.config("images", "stores/"+layout)
			cfg.Store.Layout = layout

			baseUrl, stop := startServe(t, cfg)

			resp, body := pushImage(t, baseUrl, testRepo, "v1")
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
			}

			if err := stop(); err != nil {
				t.Fatalf("Serve after cancel: %v", err)
			}

			storeDir := filepath.Join(svc.dir, "images", "stores", layout)
			for _, m := range markers {
				if _, err := os.Stat(filepath.Join(storeDir, filepath.FromSlash(m))); err != nil {
					t.Errorf("marker of the layout %s: %v", layout, err)
				}
			}

			assertS3ReadOnlyWritesNothing(t, svc, cfg, storeDir, true)

			cfg.Store.S3.Prefix = "empty/" + layout
			assertS3ReadOnlyWritesNothing(t, svc, cfg, filepath.Join(svc.dir, "images"), false)
		})
	}
}

// assertS3ReadOnlyWritesNothing serves cfg read-only, reads through it and
// checks that the backend directory dir did not change. With pushed the
// store holds the test image.
func assertS3ReadOnlyWritesNothing(
	t *testing.T,
	svc *s3Service,
	cfg Config,
	dir string,
	pushed bool,
) {
	t.Helper()

	before := listTree(t, dir)

	cfg.Serve.ReadOnly = true

	baseUrl, stop := startServe(t, cfg)

	resp, body := send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/v1", "", nil)
	if pushed && (resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest())) {
		t.Errorf("GET manifest: status %d, body %s", resp.StatusCode, body)
	}

	resp, body = send(
		t,
		http.MethodGet,
		baseUrl+"/v2/"+testRepo+"/blobs/"+digest(testLayer),
		"",
		nil,
	)
	if pushed && (resp.StatusCode != http.StatusOK || !bytes.Equal(body, testLayer)) {
		t.Errorf("GET blob: status %d, body %q", resp.StatusCode, body)
	}

	send(t, http.MethodGet, baseUrl+"/v2/_catalog", "", nil)
	send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/tags/list", "", nil)
	send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/referrers/"+digest(testManifest()), "", nil)

	assertNoWrites(t, baseUrl)

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}

	if !maps.Equal(listTree(t, dir), before) {
		t.Errorf("read-only serve of %s changed the bucket", s3Location(cfg.Store.S3))
	}
}

func TestServeS3LayoutMismatch(t *testing.T) {
	svc := startS3Service(t)
	svc.useCredentials(t, svc.accessKey, svc.secretKey)
	svc.newBucket(t, "images")

	cfg := DefaultConfig()
	cfg.Store.S3 = svc.config("images", "stores/a")
	cfg.Store.Layout = "flat"

	baseUrl, stop := startServe(t, cfg)

	if resp, body := pushImage(t, baseUrl, testRepo, "v1"); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	cfg.Store.Layout = "registry"
	cfg.Serve.Addr = "127.0.0.1:0"

	err := Serve(testDeadline(t), cfg, &bytes.Buffer{})
	for _, want := range []string{`s3 bucket "images" prefix "stores/a"`, `"flat"`, `"registry"`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf(
				"Serve on a flat store with layout registry = %v, want it to name %s",
				err,
				want,
			)
		}
	}
}

func TestPruneS3(t *testing.T) {
	svc := startS3Service(t)
	svc.useCredentials(t, svc.accessKey, svc.secretKey)
	svc.newBucket(t, "images")

	cfg := DefaultConfig()
	cfg.Store.S3 = svc.config("images", "stores/a")
	cfg.Store.Layout = "flat"

	baseUrl, stop := startServe(t, cfg)

	if resp, body := pushImage(t, baseUrl, testRepo, "v1"); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	pushBlob(t, baseUrl, otherRepo, interruptedConfig)
	pushBlob(t, baseUrl, otherRepo, interruptedLayer)

	if err := stop(); err != nil {
		t.Fatalf("Serve after cancel: %v", err)
	}

	blobPath := blobPaths["flat"]
	want := prune.Plan{
		Blobs: sortedItems(
			prune.Item{
				Path: blobPath(digest(interruptedConfig)),
				Size: int64(len(interruptedConfig)),
			},
			prune.Item{
				Path: blobPath(digest(interruptedLayer)),
				Size: int64(len(interruptedLayer)),
			},
		),
	}

	res, err := Prune(t.Context(), cfg.Store, false, nil)
	if err != nil || !reflect.DeepEqual(res, PruneResult{Plan: want, Outcome: PruneReported}) {
		t.Fatalf("Prune = %+v, %v, want the plan %+v reported", res, err, want)
	}

	res, err = Prune(t.Context(), cfg.Store, true, nil)
	if err != nil || !reflect.DeepEqual(res, PruneResult{Plan: want, Outcome: PruneRemoved}) {
		t.Fatalf("Prune with yes = %+v, %v, want the plan %+v removed", res, err, want)
	}

	storeDir := filepath.Join(svc.dir, "images", "stores", "a")
	for _, it := range want.Blobs {
		if _, err := os.Stat(filepath.Join(storeDir, filepath.FromSlash(it.Path))); err == nil {
			t.Errorf("%s is left after Prune with yes", it.Path)
		}
	}

	baseUrl, stop = startServe(t, cfg)

	resp, body := send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/manifests/v1", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest()) {
		t.Errorf("GET manifest after Prune: status %d, body %s", resp.StatusCode, body)
	}

	if err := stop(); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}
}

func TestServeS3OpenErrors(t *testing.T) {
	svc := startS3Service(t)
	svc.newBucket(t, "images")

	const (
		wrongAccess = "wrong-access-value"
		wrongSecret = "wrong-secret-value"
	)

	for _, tc := range []struct {
		name   string
		bucket string
		access string
		secret string
		want   []string
	}{
		{
			"missing bucket", "nope", svc.accessKey, svc.secretKey,
			[]string{`s3 bucket "nope" prefix "p"`, "does not exist"},
		},
		{
			"wrong secret", "images", svc.accessKey, wrongSecret,
			[]string{`s3 bucket "images" prefix "p"`, "denied"},
		},
		{
			"wrong access key", "images", wrongAccess, svc.secretKey,
			[]string{`s3 bucket "images" prefix "p"`, "denied"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc.useCredentials(t, tc.access, tc.secret)

			cfg := DefaultConfig()
			cfg.Store.S3 = svc.config(tc.bucket, "p")
			cfg.Store.Layout = "flat"
			cfg.Serve.Addr = "127.0.0.1:0"

			serveErr := Serve(testDeadline(t), cfg, &bytes.Buffer{})
			_, pruneErr := Prune(t.Context(), cfg.Store, false, nil)

			for _, err := range []error{serveErr, pruneErr} {
				if err == nil {
					t.Fatal("got nil, want an error")
				}

				for _, want := range tc.want {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not contain %s", err, want)
					}
				}

				for _, secret := range []string{svc.secretKey, wrongSecret, svc.accessKey, wrongAccess} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("error %q shows the credential %q", err, secret)
					}
				}
			}
		})
	}
}
