package ocidir

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
)

// Ref names one ref of a store: a tag or a digest of a repository. Exactly
// one of Tag and Digest is set.
type Ref struct {
	Name   string
	Tag    string
	Digest digest.Digest
}

// ParseRef parses a ref key of the form <name>:<tag> or <name>@<alg>:<hex>.
//
// The digest form is split at the last "@" and the tag form at the last ":",
// because a repository name may contain the ":" of a registry port but
// neither a tag nor a digest contains a "/".
func ParseRef(key string) (Ref, error) {
	var r Ref

	if name, dgst, ok := strings.CutLast(key, "@"); ok {
		parsed, err := digest.Parse(dgst)
		if err != nil {
			return Ref{}, fmt.Errorf("ocidir: ref %q: digest: %w", key, err)
		}

		r = Ref{Name: name, Digest: parsed}
	} else {
		name, tag, ok := strings.CutLast(key, ":")
		if !ok || strings.Contains(tag, "/") {
			return Ref{}, fmt.Errorf("ocidir: ref %q: %w", key, errNoTagOrDigest)
		}

		if !anchoredTagRegexp.MatchString(tag) {
			return Ref{}, fmt.Errorf("ocidir: ref %q: %w", key, reference.ErrTagInvalidFormat)
		}

		r = Ref{Name: name, Tag: tag}
	}

	if err := validateName(r.Name); err != nil {
		return Ref{}, fmt.Errorf("ocidir: ref %q: %w", key, err)
	}

	return r, nil
}

// String returns the ref key ParseRef parses.
func (r Ref) String() string {
	if r.Tag != "" {
		return r.Name + ":" + r.Tag
	}

	return r.Name + "@" + r.Digest.String()
}

var errNoTagOrDigest = errors.New("no :<tag> or @<digest> after the repository name")

// The anchored pattern keeps a tag such as ".." out, which the unanchored
// reference.TagRegexp would match in part.
var anchoredTagRegexp = regexp.MustCompile(`^(?:` + reference.TagRegexp.String() + `)$`)

func validateName(name string) error {
	if _, err := reference.WithName(name); err != nil {
		return fmt.Errorf("repository name %q: %w", name, err)
	}

	return nil
}
