package server_test

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
)

const (
	ubuntu      = "docker.io/library/ubuntu"
	sbomType    = "application/vnd.example.sbom.v1"
	ociLayoutV1 = `{"imageLayoutVersion":"1.0.0"}`
	refNameKey  = "org.opencontainers.image.ref.name"
)

// goldenPush is what TestModociGolden and the tests after it push.
type goldenPush struct {
	index registrytest.Index
	sbom  registrytest.Image
}

func pushGolden(t *testing.T, baseUrl string) goldenPush {
	t.Helper()

	idx := registrytest.NewIndex(t, "golden", "amd64", "arm64")
	if got := registrytest.PushIndex(t, baseUrl, ubuntu, "24.04", idx); got != idx.ManifestDigest {
		t.Fatalf("push index: Docker-Content-Digest %q, want %q", got, idx.ManifestDigest)
	}

	sbom := registrytest.NewArtifactFor(
		t, "golden-sbom", sbomType, registrytest.MediaTypeImageIndex, idx.Manifest,
	)
	pushArtifact(t, baseUrl, ubuntu, sbom)

	return goldenPush{index: idx, sbom: sbom}
}

func TestModociGolden(t *testing.T) {
	dir := t.TempDir()
	baseUrl := startServerWith(t, newModociConfig(t, dir, false))
	g := pushGolden(t, baseUrl)

	want := map[string]string{}
	refs := "refs/" + ubuntu

	addBlob := func(b []byte) { want["blobs/sha256/"+encoded(registrytest.Digest(b))] = string(b) }
	addRef := func(dir, mediaType string, manifest []byte, tag string) {
		want[dir+"/oci-layout"] = ociLayoutV1
		want[dir+"/index.json"] = refIndex(mediaType, manifest, tag)
	}

	for _, img := range g.index.Images {
		addBlob(img.Config)
		addBlob(img.Layer)
		addBlob(img.Manifest)
		addRef(
			refs+"/_sha256/"+encoded(img.ManifestDigest),
			registrytest.MediaTypeImageManifest, img.Manifest, "",
		)
	}

	addBlob(g.index.Manifest)
	addRef(
		refs+"/_sha256/"+encoded(g.index.ManifestDigest),
		registrytest.MediaTypeImageIndex, g.index.Manifest, "",
	)
	addRef(refs+"/_tag/24.04", registrytest.MediaTypeImageIndex, g.index.Manifest, "24.04")

	addBlob(g.sbom.Config)
	addBlob(g.sbom.Layer)
	addBlob(g.sbom.Manifest)
	addRef(
		refs+"/_sha256/"+encoded(g.sbom.ManifestDigest),
		registrytest.MediaTypeImageManifest, g.sbom.Manifest, "",
	)
	want[refs+"/_referrers/"+encoded(g.index.ManifestDigest)+"/"+encoded(g.sbom.ManifestDigest)] =
		g.sbom.ManifestDigest

	got := storeFiles(t, dir)

	for _, p := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[p]; !ok {
			t.Errorf("unexpected file %s", p)
		}
	}

	for _, p := range slices.Sorted(maps.Keys(want)) {
		content, ok := got[p]
		switch {
		case !ok:
			t.Errorf("missing file %s", p)
		case filepath.Base(p) == "index.json":
			assertSameJson(t, p, content, want[p])
		case string(content) != want[p]:
			t.Errorf("%s = %q, want %q", p, content, want[p])
		}
	}
}

func TestModociPullBack(t *testing.T) {
	baseUrl := startServerWith(t, newModociConfig(t, t.TempDir(), false))
	g := pushGolden(t, baseUrl)

	manifests := map[string][]byte{
		"24.04":                g.index.Manifest,
		g.index.ManifestDigest: g.index.Manifest,
		g.sbom.ManifestDigest:  g.sbom.Manifest,
	}

	var blobs [][]byte

	for _, img := range g.index.Images {
		manifests[img.ManifestDigest] = img.Manifest
		blobs = append(blobs, img.Config, img.Layer)
	}

	for ref, want := range manifests {
		resp, body := registrytest.GetManifest(t, baseUrl, ubuntu, ref)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) ||
			resp.Header.Get("Docker-Content-Digest") != registrytest.Digest(want) {
			t.Errorf("GET manifest %s: status %d, digest %q, body equal %v",
				ref, resp.StatusCode, resp.Header.Get("Docker-Content-Digest"),
				bytes.Equal(body, want))
		}
	}

	for _, want := range append(blobs, g.sbom.Config, g.sbom.Layer) {
		dgst := registrytest.Digest(want)

		resp, body := registrytest.GetBlob(t, baseUrl, ubuntu, dgst)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) ||
			resp.Header.Get("Docker-Content-Digest") != dgst {
			t.Errorf("GET blob %s: status %d, body equal %v", dgst, resp.StatusCode,
				bytes.Equal(body, want))
		}
	}
}

func TestModociListing(t *testing.T) {
	const app = "ghcr.io/owner/app"

	baseUrl := startServerWith(t, newModociConfig(t, t.TempDir(), false))

	img := registrytest.NewImage(t, "listing")
	for _, tag := range []string{"b", "a", "_c"} {
		registrytest.Push(t, baseUrl, ubuntu, tag, img)
	}

	// A repository whose manifests have no tag is still in the catalog.
	registrytest.Push(t, baseUrl, app, img.ManifestDigest, img)
	// Blobs alone make no repository.
	registrytest.PushBlob(t, baseUrl, "docker.io/library/blobs-only", img.Layer)

	assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{ubuntu, app})
	assertJsonList(t, baseUrl+"/v2/_catalog?n=1", "repositories", []string{ubuntu})
	assertJsonList(t, baseUrl+"/v2/_catalog?n=1&last="+ubuntu, "repositories", []string{app})
	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{"_c", "a", "b"})
	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list?n=1&last=_c", "tags", []string{"a"})

	resp, body := get(t, baseUrl+"/v2/"+app+"/tags/list")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("tags of %s: status %d, body %s, want 404", app, resp.StatusCode, body)
	}

	resp, body = registrytest.DeleteManifest(t, baseUrl, ubuntu, "a")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE tag a: status %d, body %s", resp.StatusCode, body)
	}

	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{"_c", "b"})

	resp, body = registrytest.DeleteManifest(t, baseUrl, ubuntu, "a")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("second DELETE tag a: status %d, body %s, want 404", resp.StatusCode, body)
	}

	// Deleting the manifest by digest removes its remaining tags too.
	resp, body = registrytest.DeleteManifest(t, baseUrl, ubuntu, img.ManifestDigest)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE %s: status %d, body %s", img.ManifestDigest, resp.StatusCode, body)
	}

	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{})
	assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{app})
}

func TestModociReferrers(t *testing.T) {
	dir := t.TempDir()
	baseUrl, stop := startStoppable(t, newModociConfig(t, dir, false))
	g := pushGolden(t, baseUrl)

	assertReferrer(t, baseUrl, g)
	stop()

	baseUrl = startServerWith(t, newModociConfig(t, dir, false))
	assertReferrer(t, baseUrl, g)

	resp, body := registrytest.DeleteManifest(t, baseUrl, ubuntu, g.sbom.ManifestDigest)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE artifact: status %d, body %s", resp.StatusCode, body)
	}

	if got := getReferrers(t, baseUrl, ubuntu, g.index.ManifestDigest); len(got) != 0 {
		t.Errorf("referrers after delete: %+v, want none", got)
	}

	marker := filepath.Join(dir, "refs", filepath.FromSlash(ubuntu), "_referrers",
		encoded(g.index.ManifestDigest), encoded(g.sbom.ManifestDigest))
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("referrer marker after delete: %v, want not exist", err)
	}
}

func assertReferrer(t *testing.T, baseUrl string, g goldenPush) {
	t.Helper()

	got := getReferrers(t, baseUrl, ubuntu, g.index.ManifestDigest)
	if len(got) != 1 || got[0].Digest != g.sbom.ManifestDigest ||
		got[0].ArtifactType != sbomType || got[0].Size != int64(len(g.sbom.Manifest)) {
		t.Errorf("referrers of the index: %+v, want the sbom", got)
	}
}
