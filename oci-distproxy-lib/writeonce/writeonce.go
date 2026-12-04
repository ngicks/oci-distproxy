// Package writeonce keeps the registry from rewriting anything a repository
// already holds.
//
// Two parts work together. NewHandler rejects a manifest push that would move
// an existing tag to a different digest, before the registry sees it. NewDriver
// wraps the storage driver so that the writes a repeated push causes become
// no-ops, and so that any other attempt to change existing content fails.
//
// A repeated push of the same tag and manifest goes through the registry
// unchanged. The registry answers it with the same headers as the first push,
// and every write it issues finds identical content and is skipped.
//
// Deletes stay allowed. A deleted manifest also loses the tags that point at
// it, so its tags can then be pushed with different content.
package writeonce

import (
	"context"
	"errors"
	"net/http"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"
)

// ErrExists reports a write of different content to an existing path.
var ErrExists = errors.New("writeonce: path exists with different content")

// TagResolver resolves a tag of a repository to its current digest.
type TagResolver interface {
	ResolveTag(ctx context.Context, repo, tag string) (dgst digest.Digest, found bool, err error)
}

// NewDriver returns a driver that never changes the content of an existing
// path of inner, except under the _uploads directories of repositories, which
// hold scratch data of uploads in progress.
//
//   - PutContent of identical content to an existing path succeeds without
//     writing. Different content fails with ErrExists, except on the layer
//     link of a non-canonical digest whose existing content is that digest,
//     which succeeds without writing. Such a link names a blob stored under
//     the digest of the link itself, which the export layouts do for an
//     upload by a non-canonical digest.
//   - Writer on an existing path fails with ErrExists, because the content
//     to compare is not known when the writer opens. The registry opens
//     writers only for upload data.
//   - Move onto existing blob data succeeds without moving. Blob data paths
//     are content-addressed and the registry verifies the upload digest
//     before the move, so the source holds the same content. The registry
//     itself skips the move when the blob exists, so only two concurrent
//     uploads of one blob reach this case. Move onto any other existing path
//     fails with ErrExists.
//   - Delete and every read pass through.
//
// Errors of inner pass through unwrapped, because the registry inspects them
// with type switches.
//
// The check and the write of one path run under a lock held by the returned
// driver, so concurrent writers to one path through it cannot both pass the
// check. Writers through another driver value or another process are not
// covered.
func NewDriver(inner storagedriver.StorageDriver) storagedriver.StorageDriver {
	return &driver{inner: inner, locks: newStripedLocks()}
}

// NewHandler returns a handler that answers a manifest PUT by tag with 409
// and the OCI error code DENIED when the tag already points at a digest other
// than the digest of the request body. It passes every other request to next.
//
// A PUT of a tag that points at the same digest goes to next, which is
// expected to store through a driver from NewDriver.
//
// Manifest PUTs of one tag through the returned handler run one at a time,
// from the tag check until next returns. A concurrent first push of a tag
// with another digest therefore sees the winner's tag and gets 409. PUTs
// through another handler value or another process are not covered.
func NewHandler(next http.Handler, tags TagResolver) http.Handler {
	return &handler{next: next, tags: tags, locks: newStripedLocks()}
}
