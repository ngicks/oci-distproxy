package registrylayout

import (
	"fmt"
	"path"

	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
)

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
