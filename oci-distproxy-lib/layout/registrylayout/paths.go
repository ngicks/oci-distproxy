package registrylayout

import (
	"fmt"

	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

func subjectDir(repo string, subject digest.Digest) (string, error) {
	if err := validate(repo, subject); err != nil {
		return "", err
	}

	return registrypath.Path{
		Kind:    registrypath.KindReferrerSubject,
		Name:    repo,
		Subject: subject,
	}.String(), nil
}

func referrerDir(repo string, subject, referrer digest.Digest) (string, error) {
	if err := validate(repo, subject); err != nil {
		return "", err
	}

	if err := referrer.Validate(); err != nil {
		return "", fmt.Errorf("referrer digest: %w", err)
	}

	return registrypath.Path{
		Kind:    registrypath.KindReferrerDir,
		Name:    repo,
		Subject: subject,
		Digest:  referrer,
	}.String(), nil
}

func revisionLinkPath(repo string, dgst digest.Digest) (string, error) {
	if err := validate(repo, dgst); err != nil {
		return "", err
	}

	return registrypath.Path{
		Kind:   registrypath.KindRevisionLink,
		Name:   repo,
		Digest: dgst,
	}.String(), nil
}

func layerLinkPath(repo string, dgst digest.Digest) (string, error) {
	if err := validate(repo, dgst); err != nil {
		return "", err
	}

	return registrypath.Path{
		Kind:   registrypath.KindLayerLink,
		Name:   repo,
		Digest: dgst,
	}.String(), nil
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

	return registrypath.Path{
		Kind: registrypath.KindTagCurrentLink,
		Name: repo,
		Tag:  tag,
	}.String(), nil
}

// blobDataPath expects a validated digest.
func blobDataPath(dgst digest.Digest) string {
	return registrypath.Path{Kind: registrypath.KindBlobData, Digest: dgst}.String()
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
