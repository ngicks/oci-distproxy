// Package registrylayout reads and extends the on-disk layout of the
// reference distribution registry through its storage driver.
package registrylayout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/mediatype"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

// Store implements referrers.Index, referrers.ManifestReader,
// simplesigning.ManifestReader, simplesigning.BlobReader and
// writeonce.TagResolver on a registry layout.
//
// The referrers index keeps one link file per subject and referrer at
//
//	<root>/docker/registry/v2/repositories/<name>/_referrers/
//	  <alg>/<subject hex>/<alg>/<referrer hex>/link
//
// holding the referrer digest. The registry's catalog walk skips directories
// of a repository whose name starts with an underscore, so the index stays
// invisible to it.
type Store struct {
	driver storagedriver.StorageDriver
}

// New returns a Store that reads and writes through driver, the driver the
// registry stores through.
func New(driver storagedriver.StorageDriver) *Store {
	return &Store{driver: driver}
}

// AddReferrer records referrer as a manifest of repo whose subject is subject.
//
// An existing entry is left untouched, so a repeated push of a referrer does
// not rewrite its link. The link content is determined by its path, so a
// concurrent AddReferrer of the same entry can only write identical content.
func (s *Store) AddReferrer(
	ctx context.Context,
	repo string,
	subject, referrer digest.Digest,
) error {
	dir, err := referrerDir(repo, subject, referrer)
	if err != nil {
		return fmt.Errorf(
			"registrylayout: add referrer %s of %s@%s: %w",
			referrer,
			repo,
			subject,
			err,
		)
	}

	link := path.Join(dir, "link")
	content := []byte(referrer.String())

	// Any other outcome of the read, including a broken link, leaves the
	// write to repair the entry.
	existing, err := s.driver.GetContent(ctx, link)
	if err == nil && bytes.Equal(existing, content) {
		return nil
	}

	if err := s.driver.PutContent(ctx, link, content); err != nil {
		return fmt.Errorf(
			"registrylayout: add referrer %s of %s@%s: %w",
			referrer,
			repo,
			subject,
			err,
		)
	}

	return nil
}

// RemoveReferrer drops the entry AddReferrer recorded. Removing a missing
// entry succeeds.
//
// Empty parent directories stay, because removing them races with a
// concurrent AddReferrer under the same subject.
func (s *Store) RemoveReferrer(
	ctx context.Context,
	repo string,
	subject, referrer digest.Digest,
) error {
	dir, err := referrerDir(repo, subject, referrer)
	if err != nil {
		return fmt.Errorf(
			"registrylayout: remove referrer %s of %s@%s: %w", referrer, repo, subject, err,
		)
	}

	if err := s.driver.Delete(ctx, dir); err != nil && !isNotFound(err) {
		return fmt.Errorf(
			"registrylayout: remove referrer %s of %s@%s: %w", referrer, repo, subject, err,
		)
	}

	return nil
}

// Referrers returns the referrers recorded for subject in repo. An unknown
// repository or subject has none.
func (s *Store) Referrers(
	ctx context.Context,
	repo string,
	subject digest.Digest,
) ([]digest.Digest, error) {
	dir, err := subjectDir(repo, subject)
	if err != nil {
		return nil, fmt.Errorf("registrylayout: list referrers of %s@%s: %w", repo, subject, err)
	}

	algDirs, err := s.list(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("registrylayout: list referrers of %s@%s: %w", repo, subject, err)
	}

	var out []digest.Digest

	for _, algDir := range algDirs {
		entryDirs, err := s.list(ctx, algDir)
		if err != nil {
			return nil, fmt.Errorf(
				"registrylayout: list referrers of %s@%s: %w", repo, subject, err,
			)
		}

		for _, entryDir := range entryDirs {
			dgst, ok, err := s.readLink(ctx, path.Join(entryDir, "link"))
			if err != nil {
				return nil, fmt.Errorf(
					"registrylayout: list referrers of %s@%s: %w", repo, subject, err,
				)
			}

			if ok {
				out = append(out, dgst)
			}
		}
	}

	return out, nil
}

// ReadManifest reads the manifest dgst of repo the way the registry resolves
// it: the repository must link the revision, and the content comes from the
// shared blob store.
//
// The media type comes from mediatype.OfManifest, because the registry does
// not store the Content-Type of the push.
func (s *Store) ReadManifest(
	ctx context.Context,
	repo string,
	dgst digest.Digest,
) (string, []byte, error) {
	revision, err := revisionLinkPath(repo, dgst)
	if err != nil {
		return "", nil, fmt.Errorf("registrylayout: read manifest %s@%s: %w", repo, dgst, err)
	}

	if _, err := s.driver.Stat(ctx, revision); err != nil {
		return "", nil, fmt.Errorf(
			"registrylayout: read manifest %s@%s: revision link: %w", repo, dgst, notFound(err),
		)
	}

	body, err := s.driver.GetContent(ctx, blobDataPath(dgst))
	if err != nil {
		return "", nil, fmt.Errorf(
			"registrylayout: read manifest %s@%s: blob data: %w", repo, dgst, notFound(err),
		)
	}

	mediaType, err := mediatype.OfManifest(body)
	if err != nil {
		return "", nil, fmt.Errorf("registrylayout: read manifest %s@%s: %w", repo, dgst, err)
	}

	return mediaType, body, nil
}

// ReadManifestLimited reads the manifest dgst of repo as ReadManifest does,
// and refuses a manifest larger than maxSize bytes with an error matching
// simplesigning.ErrManifestTooLarge. It returns an error matching
// fs.ErrNotExist when repo does not hold the manifest.
//
// The body is not parsed. The caller parses it into the type it expects.
func (s *Store) ReadManifestLimited(
	ctx context.Context,
	repo string,
	dgst digest.Digest,
	maxSize int64,
) ([]byte, error) {
	revision, err := revisionLinkPath(repo, dgst)
	if err != nil {
		return nil, fmt.Errorf("registrylayout: read manifest %s@%s: %w", repo, dgst, err)
	}

	body, err := s.readLinked(ctx, revision, "revision link", dgst, maxSize)
	if _, ok := errors.AsType[sizeLimitError](err); ok {
		err = fmt.Errorf("%w: %w", simplesigning.ErrManifestTooLarge, err)
	}

	if err != nil {
		return nil, fmt.Errorf("registrylayout: read manifest %s@%s: %w", repo, dgst, err)
	}

	return body, nil
}

// ReadBlob reads the blob dgst of repo the way the registry resolves it: the
// repository must link the layer, and the content comes from the shared blob
// store. It refuses a blob larger than maxSize bytes before reading it, and
// returns an error matching fs.ErrNotExist when repo does not hold the blob.
//
// The content is not checked against dgst. The caller knows which algorithm
// and size it expects.
func (s *Store) ReadBlob(
	ctx context.Context,
	repo string,
	dgst digest.Digest,
	maxSize int64,
) ([]byte, error) {
	link, err := layerLinkPath(repo, dgst)
	if err != nil {
		return nil, fmt.Errorf("registrylayout: read blob %s@%s: %w", repo, dgst, err)
	}

	content, err := s.readLinked(ctx, link, "layer link", dgst, maxSize)
	if err != nil {
		return nil, fmt.Errorf("registrylayout: read blob %s@%s: %w", repo, dgst, err)
	}

	return content, nil
}

// ResolveTag returns the digest the tag of repo points at, read from
// repositories/<name>/_manifests/tags/<tag>/current/link. found is false when
// the tag does not exist.
func (s *Store) ResolveTag(ctx context.Context, repo, tag string) (digest.Digest, bool, error) {
	link, err := tagCurrentLinkPath(repo, tag)
	if err != nil {
		return "", false, fmt.Errorf("registrylayout: resolve tag %s:%s: %w", repo, tag, err)
	}

	dgst, found, err := s.readLink(ctx, link)
	if err != nil {
		return "", false, fmt.Errorf("registrylayout: resolve tag %s:%s: %w", repo, tag, err)
	}

	return dgst, found, nil
}

var anchoredTagRegexp = regexp.MustCompile(`^(?:` + reference.TagRegexp.String() + `)$`)

// sizeLimitError is the error of readLinked for data larger than its limit.
// size is -1 when the read found the excess.
type sizeLimitError struct {
	size, limit int64
}

func (e sizeLimitError) Error() string {
	if e.size < 0 {
		return fmt.Sprintf("more than %d bytes", e.limit)
	}

	return fmt.Sprintf("size %d is above %d bytes", e.size, e.limit)
}

// readLinked reads the blob data of dgst once link exists. linkName names
// the link in errors. It refuses data larger than maxSize bytes before and
// while reading it.
func (s *Store) readLinked(
	ctx context.Context,
	link, linkName string,
	dgst digest.Digest,
	maxSize int64,
) ([]byte, error) {
	if _, err := s.driver.Stat(ctx, link); err != nil {
		return nil, fmt.Errorf("%s: %w", linkName, notFound(err))
	}

	data := blobDataPath(dgst)

	info, err := s.driver.Stat(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("blob data: %w", notFound(err))
	}

	if info.Size() > maxSize {
		return nil, sizeLimitError{size: info.Size(), limit: maxSize}
	}

	r, err := s.driver.Reader(ctx, data, 0)
	if err != nil {
		return nil, fmt.Errorf("blob data: %w", notFound(err))
	}
	defer r.Close()

	// The data may grow between Stat and the read on a store that another
	// process writes to.
	content, err := io.ReadAll(io.LimitReader(r, maxSize+1))
	if err != nil {
		return nil, err
	}

	if int64(len(content)) > maxSize {
		return nil, sizeLimitError{size: -1, limit: maxSize}
	}

	return content, nil
}

// list returns the child paths of dir, or none when dir does not exist.
func (s *Store) list(ctx context.Context, dir string) ([]string, error) {
	children, err := s.driver.List(ctx, dir)
	if err != nil {
		if isNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return children, nil
}

// readLink reports ok false when the link does not exist, which also happens
// while a concurrent writer has created the directory only.
func (s *Store) readLink(ctx context.Context, p string) (digest.Digest, bool, error) {
	content, err := s.driver.GetContent(ctx, p)
	if err != nil {
		if isNotFound(err) {
			return "", false, nil
		}

		return "", false, err
	}

	dgst, err := digest.Parse(strings.TrimSpace(string(content)))
	if err != nil {
		return "", false, fmt.Errorf("link %s: %w", p, err)
	}

	return dgst, true, nil
}

func isNotFound(err error) bool {
	_, ok := errors.AsType[storagedriver.PathNotFoundError](err)
	return ok
}

// notFound makes a driver's missing-path error match fs.ErrNotExist, which is
// how referrers.ManifestReader reports a missing manifest.
func notFound(err error) error {
	if isNotFound(err) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}

	return err
}
