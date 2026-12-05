package server_test

import (
	"bytes"
	"context"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

func TestServerPushPull(t *testing.T) { forEachKind(t, registryKinds, testServerPushPull) }

func testServerPushPull(t *testing.T, st testStore) {
	baseUrl := startServerWith(t, newConfigOn(st.inner(t)))

	resp, body := get(t, baseUrl+"/v2/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
	}

	repos := []string{"docker.io/library/ubuntu", "ghcr.io/owner/app"}
	img := registrytest.NewImage(t, "server-test")

	for _, repo := range repos {
		pushed := registrytest.Push(t, baseUrl, repo, "latest", img)
		if pushed != img.ManifestDigest {
			t.Errorf("push %s: Docker-Content-Digest %q, want %q", repo, pushed, img.ManifestDigest)
		}
	}

	for _, repo := range repos {
		for _, ref := range []string{"latest", img.ManifestDigest} {
			resp, body := registrytest.GetManifest(t, baseUrl, repo, ref)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET manifest %s@%s: status %d, body %s", repo, ref, resp.StatusCode, body)
			}

			if got := resp.Header.Get("Docker-Content-Digest"); got != img.ManifestDigest {
				t.Errorf(
					"GET manifest %s@%s: Docker-Content-Digest %q, want %q",
					repo,
					ref,
					got,
					img.ManifestDigest,
				)
			}

			if !bytes.Equal(body, img.Manifest) {
				t.Errorf("GET manifest %s@%s: body differs from the pushed manifest", repo, ref)
			}
		}

		for _, blob := range [][]byte{img.Config, img.Layer} {
			resp, body := registrytest.GetBlob(t, baseUrl, repo, registrytest.Digest(blob))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET blob %s: status %d", repo, resp.StatusCode)
			}

			if !bytes.Equal(body, blob) {
				t.Errorf("GET blob %s: body differs from the pushed blob", repo)
			}
		}
	}

	files := slices.Collect(maps.Keys(st.files(t)))

	for _, p := range []string{
		"docker/registry/v2/blobs/",
		"docker/registry/v2/repositories/docker.io/library/ubuntu/_manifests/",
		"docker/registry/v2/repositories/ghcr.io/owner/app/_manifests/",
	} {
		if !slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, p) }) {
			t.Errorf("store layout: no file below %s", p)
		}
	}
}

func TestServerNotFound(t *testing.T) {
	baseUrl := startServer(t, t.TempDir())

	registrytest.Push(
		t,
		baseUrl,
		"docker.io/library/ubuntu",
		"latest",
		registrytest.NewImage(t, "not-found"),
	)

	for _, c := range []struct {
		repo, ref string
	}{
		{"docker.io/library/missing", "latest"},
		{"docker.io/library/ubuntu", "missing"},
		{"docker.io/library/ubuntu", registrytest.Digest([]byte("missing"))},
	} {
		resp, body := registrytest.GetManifest(t, baseUrl, c.repo, c.ref)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf(
				"GET manifest %s:%s: status %d, want 404, body %s",
				c.repo,
				c.ref,
				resp.StatusCode,
				body,
			)
		}
	}
}

func TestServerDelete(t *testing.T) { forEachKind(t, registryKinds, testServerDelete) }

func testServerDelete(t *testing.T, st testStore) {
	baseUrl := startServerWith(t, newConfigOn(st.inner(t)))

	const repo = "docker.io/library/ubuntu"

	img := registrytest.NewImage(t, "delete")
	registrytest.Push(t, baseUrl, repo, "latest", img)

	for _, p := range []string{
		"/v2/" + repo + "/manifests/" + img.ManifestDigest,
		"/v2/" + repo + "/blobs/" + registrytest.Digest(img.Layer),
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, baseUrl+p, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}

		resp, body := registrytest.Do(t, req)
		if resp.StatusCode != http.StatusAccepted {
			t.Errorf("DELETE %s: status %d, want 202, body %s", p, resp.StatusCode, body)
		}

		resp, body = get(t, baseUrl+p)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s after delete: status %d, want 404, body %s", p, resp.StatusCode, body)
		}
	}
}

func TestServerShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	running, err := server.Start(
		ctx,
		newConfig(t, t.TempDir()),
		"127.0.0.1:0",
	)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := running.Addr().String()

	resp, body := get(t, "http://"+addr+"/v2/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
	}

	cancel()

	if err := running.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = conn.Close()

		t.Fatalf("dial %s after shutdown: connected, want refused", addr)
	}
}

func TestStartListenError(t *testing.T) {
	_, err := server.Start(
		t.Context(),
		newConfig(t, t.TempDir()),
		"127.0.0.1:-1",
	)
	if err == nil {
		t.Fatal("Start: expected an error for an invalid address, got nil")
	}
}

func TestNewIndexWithoutManifests(t *testing.T) {
	driver := newDriver(t, t.TempDir())

	_, err := server.New(
		t.Context(),
		server.Config{Driver: driver, Index: registrylayout.New(driver)},
	)
	if err == nil {
		t.Fatal("New: expected an error for Index without Manifests, got nil")
	}
}

func TestNewNilDriver(t *testing.T) {
	if _, err := server.New(t.Context(), server.Config{}); err == nil {
		t.Fatal("New: expected an error for a nil Driver, got nil")
	}
}
