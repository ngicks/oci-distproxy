package server_test

import (
	"bytes"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/fileservertest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// TestFlatHttpPublishThenServe pushes through a server that writes to a
// file server, then serves the same file server read-only.
func TestFlatHttpPublishThenServe(t *testing.T) {
	dir := t.TempDir()
	files := fileservertest.Start(t, dir)
	cfg, st := newHttpStoreConfig(t, files, false)
	baseUrl, stop := startStoppable(t, cfg)

	g := pushGolden(t, baseUrl)

	chunked := registrytest.NewImage(t, "chunked")
	registrytest.PushBlobChunked(t, baseUrl, app, chunked.Config, 7)
	registrytest.PushBlobChunked(t, baseUrl, app, chunked.Layer, 5)
	registrytest.PushManifest(
		t, baseUrl, app, "chunked", registrytest.MediaTypeImageManifest, chunked.Manifest,
	)

	assertPullBack(t, baseUrl, g)
	assertReferrer(t, baseUrl, g)
	assertChunkedPull(t, baseUrl, chunked)
	assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{ubuntu, app})
	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{"24.04"})

	reqs := files.Requests()
	assertOnlyGetHeadPut(t, reqs)
	assertOnlyFlatFiles(t, dir)
	logRequestSummary(t, reqs)

	for p, n := range countPuts(reqs) {
		if p != "/refset.json" && n != 1 {
			t.Errorf("%s was sent with %d PUTs, want 1", p, n)
		}
	}

	// The registry removes each finished upload directory. Only the
	// directories of the repositories may stay.
	if got := stageFiles(t, st.stage); len(got) != 0 {
		t.Errorf("stage directory after the push holds %v", got)
	}

	stop()

	files.Reset()

	readUrl := startServerWith(
		t, newExportConfigOn(t, newHttpDriver(t, files, false), exportlayout.Flat, false),
	)

	assertPullBack(t, readUrl, g)
	assertReferrer(t, readUrl, g)
	assertChunkedPull(t, readUrl, chunked)
	assertJsonList(t, readUrl+"/v2/_catalog", "repositories", []string{ubuntu, app})
	assertOnlyGetHeadPut(t, files.Requests())

	if puts := countPuts(files.Requests()); len(puts) != 0 {
		t.Errorf("read-only server sent PUTs %v", puts)
	}
}

// TestFlatHttpRestartWithEmptyStage starts a second server with a new empty
// stage directory. The state lives in refset.json on the file server.
func TestFlatHttpRestartWithEmptyStage(t *testing.T) {
	files := fileservertest.Start(t, t.TempDir())

	cfg, _ := newHttpStoreConfig(t, files, false)
	baseUrl, stop := startStoppable(t, cfg)
	g := pushGolden(t, baseUrl)

	stop()

	cfg, _ = newHttpStoreConfig(t, files, false)
	baseUrl = startServerWith(t, cfg)

	assertPullBack(t, baseUrl, g)
	assertReferrer(t, baseUrl, g)

	img := registrytest.NewImage(t, "after-restart")
	registrytest.Push(t, baseUrl, ubuntu, "after", img)
	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{"24.04", "after"})
	assertOnlyGetHeadPut(t, files.Requests())
}

// TestFlatHttpBlobDeleteWritesNothing deletes a blob through the registry
// API. The delete is a mark in memory, so the file server sees no write.
func TestFlatHttpBlobDeleteWritesNothing(t *testing.T) {
	dir := t.TempDir()
	files := fileservertest.Start(t, dir, fileservertest.WithDelete())
	cfg, _ := newHttpStoreConfig(t, files, false)
	baseUrl := startServerWith(t, cfg)

	blob := []byte("blob deleted over http")
	dgst := registrytest.Digest(blob)
	registrytest.PushBlob(t, baseUrl, ubuntu, blob)

	files.Reset()

	resp, body := registrytest.DeleteBlob(t, baseUrl, ubuntu, dgst)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE blob: status %d, body %s", resp.StatusCode, body)
	}

	// The registry and the layer link check that the blob exists before
	// they mark it, which takes a HEAD.
	name := "/" + flatName(dgst)
	for _, r := range files.Requests() {
		if r.Method != http.MethodHead || r.Path != name {
			t.Errorf("blob delete sent %s %s, want only HEAD %s", r.Method, r.Path, name)
		}
	}

	assertHead(t, baseUrl, ubuntu, dgst, http.StatusNotFound)

	if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil ||
		!bytes.Equal(got, blob) {
		t.Errorf("pool file after delete: equal %v, %v", bytes.Equal(got, blob), err)
	}
}

// TestFlatHttpAliasCopy uploads a layer by its sha512 digest. Each digest
// gets a pool file, sent with one PUT each.
func TestFlatHttpAliasCopy(t *testing.T) {
	dir := t.TempDir()
	files := fileservertest.Start(t, dir)
	cfg, _ := newHttpStoreConfig(t, files, false)
	baseUrl := startServerWith(t, cfg)

	img := newAliasImage("http")
	img.push(t, baseUrl, ubuntu)
	img.assertPull(t, baseUrl, ubuntu)

	puts := countPuts(files.Requests())

	for _, dgst := range []string{img.layerSha256, img.layerSha512} {
		name := "/" + flatName(dgst)
		if puts[name] != 1 {
			t.Errorf("%s was sent with %d PUTs, want 1", name, puts[name])
		}

		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil ||
			!bytes.Equal(got, img.layer) {
			t.Errorf("%s: equal %v, %v", name, bytes.Equal(got, img.layer), err)
		}
	}

	assertOnlyGetHeadPut(t, files.Requests())
	assertOnlyFlatFiles(t, dir)
}

// TestFlatHttpWriteOnceSendsNoSecondPut pushes the same content twice with
// write-once on.
func TestFlatHttpWriteOnceSendsNoSecondPut(t *testing.T) {
	files := fileservertest.Start(t, t.TempDir())
	cfg, _ := newHttpStoreConfig(t, files, true)
	baseUrl := startServerWith(t, cfg)

	pushGolden(t, baseUrl)
	files.Reset()
	pushGolden(t, baseUrl)

	if puts := countPuts(files.Requests()); len(puts) != 0 {
		t.Errorf("second push sent PUTs %v", slices.Sorted(maps.Keys(puts)))
	}

	other := registrytest.NewImage(t, "write-once-http")
	registrytest.PushBlob(t, baseUrl, ubuntu, other.Config)
	registrytest.PushBlob(t, baseUrl, ubuntu, other.Layer)

	resp, body := putManifest(t, baseUrl, ubuntu, "24.04", other.Manifest)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("PUT another manifest as 24.04: status %d, want 409, body %s",
			resp.StatusCode, body)
	}
}

func assertChunkedPull(t *testing.T, baseUrl string, img registrytest.Image) {
	t.Helper()

	resp, body := registrytest.GetManifest(t, baseUrl, app, "chunked")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, img.Manifest) {
		t.Errorf("GET %s:chunked: status %d, body equal %v",
			app, resp.StatusCode, bytes.Equal(body, img.Manifest))
	}

	for _, want := range [][]byte{img.Config, img.Layer} {
		resp, body := registrytest.GetBlob(t, baseUrl, app, registrytest.Digest(want))
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) {
			t.Errorf("GET blob %s: status %d, body equal %v",
				registrytest.Digest(want), resp.StatusCode, bytes.Equal(body, want))
		}
	}
}

// logRequestSummary logs the count of requests per method and path shape,
// which shows what a push costs on the file server.
func logRequestSummary(t *testing.T, reqs []fileservertest.Request) {
	t.Helper()

	counts := map[string]int{}

	for _, r := range reqs {
		shape := r.Path
		if poolFileRegexp.MatchString(r.Path) {
			shape = "/<alg>_<hex>"
		}

		counts[r.Method+" "+shape]++
	}

	for _, k := range slices.Sorted(maps.Keys(counts)) {
		t.Logf("%4d %s", counts[k], k)
	}
}

func flatName(dgst string) string {
	return strings.Replace(dgst, ":", "_", 1)
}
