// Package registrylayout reads and extends the on-disk layout of the
// reference distribution registry through its storage driver.
package registrylayout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
)

// Store implements referrers.Index, referrers.ManifestReader and
// writeonce.TagResolver on a registry layout.
//
// The referrers index keeps one link file per subject and referrer at
//
//	<root>/docker/registry/v2/repositories/<name>/_referrers/<alg>/<subject hex>/<alg>/<referrer
//
// hex>/link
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
	if existing, err := s.driver.GetContent(
		ctx,
		link,
	); err == nil &&
		bytes.Equal(existing, content) {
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
// The media type is the manifest's mediaType field. The field is optional in
// OCI manifests, and the registry does not store the Content-Type of the
// push. A manifest without it is taken as an image index when it has a
// manifests field and as an image manifest otherwise.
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

	var m mediaTypeFields
	if err := json.Unmarshal(body, &m); err != nil {
		return "", nil, fmt.Errorf("registrylayout: read manifest %s@%s: %w", repo, dgst, err)
	}

	return m.resolve(), body, nil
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

const (
	repositoriesRoot = "/docker/registry/v2/repositories"
	blobsRoot        = "/docker/registry/v2/blobs"

	mediaTypeImageIndex    = "application/vnd.oci.image.index.v1+json"
	mediaTypeImageManifest = "application/vnd.oci.image.manifest.v1+json"
)

var anchoredTagRegexp = regexp.MustCompile(`^(?:` + reference.TagRegexp.String() + `)$`)

type mediaTypeFields struct {
	MediaType string          `json:"mediaType"`
	Manifests json.RawMessage `json:"manifests"`
}

func (m mediaTypeFields) resolve() string {
	switch {
	case m.MediaType != "":
		return m.MediaType
	case m.Manifests != nil:
		return mediaTypeImageIndex
	default:
		return mediaTypeImageManifest
	}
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

func subjectDir(repo string, subject digest.Digest) (string, error) {
	if err := validate(repo, subject); err != nil {
		return "", err
	}

	return path.Join(
		repositoriesRoot, repo, "_referrers", subject.Algorithm().String(), subject.Encoded(),
	), nil
}

func referrerDir(repo string, subject, referrer digest.Digest) (string, error) {
	dir, err := subjectDir(repo, subject)
	if err != nil {
		return "", err
	}

	if err := referrer.Validate(); err != nil {
		return "", fmt.Errorf("referrer digest: %w", err)
	}

	return path.Join(dir, referrer.Algorithm().String(), referrer.Encoded()), nil
}

func revisionLinkPath(repo string, dgst digest.Digest) (string, error) {
	if err := validate(repo, dgst); err != nil {
		return "", err
	}

	return path.Join(
		repositoriesRoot, repo, "_manifests", "revisions",
		dgst.Algorithm().String(), dgst.Encoded(), "link",
	), nil
}

func tagCurrentLinkPath(repo, tag string) (string, error) {
	if _, err := reference.WithName(repo); err != nil {
		return "", fmt.Errorf("repository name: %w", err)
	}

	// The anchored pattern keeps a tag such as ".." from escaping the tags
	// directory.
	if !anchoredTagRegexp.MatchString(tag) {
		return "", fmt.Errorf("tag %q: %w", tag, reference.ErrTagInvalidFormat)
	}

	return path.Join(repositoriesRoot, repo, "_manifests", "tags", tag, "current", "link"), nil
}

// blobDataPath expects a validated digest.
func blobDataPath(dgst digest.Digest) string {
	hex := dgst.Encoded()
	return path.Join(blobsRoot, dgst.Algorithm().String(), hex[:2], hex, "data")
}

// validate keeps a repository name or digest from escaping the layout once
// joined into a path.
func validate(repo string, dgst digest.Digest) error {
	if _, err := reference.WithName(repo); err != nil {
		return fmt.Errorf("repository name: %w", err)
	}

	if err := dgst.Validate(); err != nil {
		return fmt.Errorf("digest: %w", err)
	}

	return nil
}

func isNotFound(err error) bool {
	var notFound storagedriver.PathNotFoundError
	return errors.As(err, &notFound)
}

// notFound makes a driver's missing-path error match fs.ErrNotExist, which is
// how referrers.ManifestReader reports a missing manifest.
func notFound(err error) error {
	if isNotFound(err) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}

	return err
}
