package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

func newModociConfig(t *testing.T, dir string, writeOnce bool) server.Config {
	t.Helper()

	exp, err := exportlayout.New(newDriver(t, dir), exportlayout.ModifiedOci)
	if err != nil {
		t.Fatalf("exportlayout.New: %v", err)
	}

	store := registrylayout.New(exp)

	return server.Config{
		Driver:    exp,
		Index:     store,
		Manifests: store,
		Tags:      store,
		WriteOnce: writeOnce,
	}
}

// startStoppable starts a server that the returned function stops before
// the test ends.
func startStoppable(t *testing.T, cfg server.Config) (string, func()) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())

	running, err := server.Start(ctx, cfg, "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}

	stopped := false
	stop := func() {
		if stopped {
			return
		}

		stopped = true

		cancel()

		if err := running.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
	}

	t.Cleanup(stop)

	return "http://" + running.Addr().String(), stop
}

func pushArtifact(t *testing.T, baseUrl, repo string, artifact registrytest.Image) {
	t.Helper()

	registrytest.PushBlob(t, baseUrl, repo, artifact.Config)
	registrytest.PushBlob(t, baseUrl, repo, artifact.Layer)
	registrytest.PushManifest(
		t, baseUrl, repo, artifact.ManifestDigest,
		registrytest.MediaTypeImageManifest, artifact.Manifest,
	)
}

// storeFiles returns the content of every file of a store by
// slash-separated path, without the uploads in progress.
func storeFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()

	out := map[string][]byte{}

	for p, state := range snapshot(t, dir) {
		out[p] = state.content
	}

	return out
}

func refIndex(mediaType string, manifest []byte, tag string) string {
	desc := `{"mediaType":"` + mediaType + `","digest":"` + registrytest.Digest(manifest) +
		`","size":` + strconv.Itoa(len(manifest))
	if tag != "" {
		desc += `,"annotations":{"` + refNameKey + `":"` + tag + `"}`
	}

	return `{"schemaVersion":2,"mediaType":"` + registrytest.MediaTypeImageIndex +
		`","manifests":[` + desc + `}]}`
}

func assertSameJson(t *testing.T, name string, got []byte, want string) {
	t.Helper()

	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}

	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s: want: %v", name, err)
	}

	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}

func assertJsonList(t *testing.T, u, key string, want []string) {
	t.Helper()

	resp, body := get(t, u)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d, body %s", u, resp.StatusCode, body)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("GET %s: decode %s: %v", u, body, err)
	}

	var got []string
	if err := json.Unmarshal(fields[key], &got); err != nil {
		t.Fatalf("GET %s: decode %s of %s: %v", u, key, body, err)
	}

	if !slices.Equal(got, want) {
		t.Errorf("GET %s: %s %v, want %v", u, key, got, want)
	}
}
