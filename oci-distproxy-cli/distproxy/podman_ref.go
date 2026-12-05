package distproxy

import (
	"fmt"
	"strings"

	"github.com/distribution/reference"
)

// fullNameExample shows the form of image ref the podman commands take.
const fullNameExample = "docker.io/library/ubuntu:24.04"

// imageRef is an image ref that names its registry host.
type imageRef struct {
	// given is the ref as the user wrote it.
	given string
	// named is the ref as podman reads it, with docker.io/ubuntu expanded to
	// docker.io/library/ubuntu.
	named reference.Named
}

// parseImageRef accepts an image ref by full name: the first component is a
// registry host, which holds a dot or is localhost, as podman decides it.
// The wrapper never reads the registries.conf of the user, so a short name
// such as ubuntu could only fail against the generated one. A registry host
// with a port or an IPv6 address is refused, because the storage path rule
// of the registry rejects the colon and a store cannot hold such a
// repository.
func parseImageRef(ref string) (imageRef, error) {
	if strings.Contains(ref, "://") {
		return imageRef{}, fmt.Errorf(
			"image ref %q has a transport prefix: give the image name without it, such as %s",
			ref, fullNameExample,
		)
	}

	// Parse applies no default, so the name stays as written.
	parsed, err := reference.Parse(ref)
	if err != nil {
		return imageRef{}, fmt.Errorf(
			"invalid image ref %q: %w: a full name such as %s is required",
			ref, err, fullNameExample,
		)
	}

	named, ok := parsed.(reference.Named)
	if !ok {
		return imageRef{}, fmt.Errorf(
			"image ref %q has no name: a full name such as %s is required", ref, fullNameExample,
		)
	}

	// Parse reads my_org.x/app as a path without a domain, because the
	// domain grammar admits no underscore.
	host, _, found := strings.Cut(named.Name(), "/")
	if !found || host != reference.Domain(named) ||
		!strings.ContainsAny(host, ".:") && host != "localhost" {
		return imageRef{}, fmt.Errorf(
			"image ref %q has no registry host: a full name such as %s is required",
			ref, fullNameExample,
		)
	}

	if strings.Contains(host, ":") {
		return imageRef{}, fmt.Errorf(
			"image ref %q names the registry host %q: "+
				"a store cannot hold a registry host with a port or an IPv6 address yet",
			ref, host,
		)
	}

	normalized, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return imageRef{}, fmt.Errorf("invalid image ref %q: %w", ref, err)
	}

	return imageRef{given: ref, named: normalized}, nil
}

// parseImageRefs parses every ref with parseImageRef.
func parseImageRefs(refs []string) ([]imageRef, error) {
	parsed := make([]imageRef, 0, len(refs))

	for _, ref := range refs {
		r, err := parseImageRef(ref)
		if err != nil {
			return nil, err
		}

		parsed = append(parsed, r)
	}

	return parsed, nil
}

// host returns the registry host of r.
func (r imageRef) host() string {
	return reference.Domain(r.named)
}

// repository returns the repository of r as the store holds it.
func (r imageRef) repository() string {
	return r.named.Name()
}

// bare reports whether r names a repository without tag and digest.
func (r imageRef) bare() bool {
	_, tagged := r.named.(reference.Tagged)
	_, digested := r.named.(reference.Digested)

	return !tagged && !digested
}
