package server_test

import (
	"bytes"
	"crypto/rand"
	"net/http"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

// chunkedBlobSize spans more than one part of the 5 MiB minimum of a
// multipart upload, and chunkedChunkSize keeps every PATCH below it, so a
// bucket store resumes a multipart upload with small parts on every PATCH.
const (
	chunkedBlobSize  = 6<<20 + 12345
	chunkedChunkSize = 1 << 20
)

func TestExportChunkedPush(t *testing.T) {
	for _, c := range exportCases {
		t.Run(c.name, func(t *testing.T) {
			st := c.newStore(t)
			assertChunkedPush(t, st, c.config(t, st, false))
		})
	}
}

func TestRegistryChunkedPush(t *testing.T) {
	forEachKind(t, registryKinds, func(t *testing.T, st testStore) {
		assertChunkedPush(t, st, newExportConfigOn(t, st.inner(t), exportlayout.Registry, false))
	})
}

// assertChunkedPush pushes a blob in small chunks, pulls it back and checks
// that no upload remains in the store.
func assertChunkedPush(t *testing.T, st testStore, cfg server.Config) {
	t.Helper()

	baseUrl := startServerWith(t, cfg)

	blob := make([]byte, chunkedBlobSize)
	_, _ = rand.Read(blob)
	dgst := registrytest.Digest(blob)

	registrytest.PushBlobChunked(t, baseUrl, ubuntu, blob, chunkedChunkSize)

	resp, body := registrytest.GetBlob(t, baseUrl, ubuntu, dgst)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, blob) {
		t.Errorf("GET blob %s: status %d, %d bytes, want %d", dgst, resp.StatusCode,
			len(body), len(blob))
	}

	assertBucketHoldsOnlyStore(t, st)
}
