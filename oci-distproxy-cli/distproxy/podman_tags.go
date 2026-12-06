package distproxy

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"

	"github.com/distribution/reference"
)

// tagsPageSize is the page size the wrapper asks the tag list for.
const tagsPageSize = 1000

// storeTagRefs returns <repository>:<tag> for every tag of every repository
// that h serves, sorted. The repository is the name podman reaches it by,
// with the real registry host in place of its alias. A repository whose
// name starts with no registry host is skipped, because podman would pull
// it under another name. A manifest without a tag gives no ref.
func storeTagRefs(ctx context.Context, h http.Handler) ([]string, error) {
	repos, err := storeRepositories(ctx, h)
	if err != nil {
		return nil, err
	}

	var refs []string

	for _, repo := range repos {
		name, _, ok := podmanRepository(repo)
		if !ok {
			continue
		}

		tags, err := repositoryTags(ctx, h, repo)
		if err != nil {
			return nil, err
		}

		for _, tag := range tags {
			refs = append(refs, name+":"+tag)
		}
	}

	slices.Sort(refs)

	return refs, nil
}

// expandAllTags replaces every ref, a repository without tag and digest, by
// <repository>:<tag> for every tag of the repository that h serves. It asks
// h by the stored name of the repository and returns the name podman reads.
func expandAllTags(ctx context.Context, h http.Handler, refs []imageRef) ([]string, error) {
	var expanded []string

	for _, ref := range refs {
		tags, err := repositoryTags(ctx, h, ref.stored)
		if err != nil {
			return nil, err
		}

		if len(tags) == 0 {
			return nil, fmt.Errorf("--all-tags: the store holds no tag of %s", ref.repository())
		}

		for _, tag := range tags {
			expanded = append(expanded, ref.repository()+":"+tag)
		}
	}

	return expanded, nil
}

// tagsResponse is the body of GET /v2/<name>/tags/list.
type tagsResponse struct {
	Tags []string `json:"tags"`
}

// repositoryTags lists the tags of repo that h serves, sorted, following the
// pages of the tag list. A repository the registry does not know has no tag.
// A tag outside the tag grammar is an error naming it.
func repositoryTags(ctx context.Context, h http.Handler, repo string) ([]string, error) {
	var (
		tags []string
		last string
	)

	path := "/v2/" + repo + "/tags/list"

	for {
		q := url.Values{"n": {fmt.Sprint(tagsPageSize)}}
		if last != "" {
			q.Set("last", last)
		}

		var body tagsResponse

		status, header, err := getJson(ctx, h, path, q, &body, http.StatusNotFound)
		if err != nil {
			return nil, err
		}

		if status == http.StatusNotFound {
			return nil, nil
		}

		tags = append(tags, body.Tags...)

		// The registry sets a Link header with rel="next" when more tags
		// follow.
		if header.Get("Link") == "" {
			break
		}

		if len(body.Tags) == 0 || body.Tags[len(body.Tags)-1] == last {
			return nil, fmt.Errorf("GET %s: page after %q does not advance", path, last)
		}

		last = body.Tags[len(body.Tags)-1]
	}

	// The modified-oci layout lists a tag by the name of its directory, so a
	// hand-made directory can list a tag the registry would never store.
	// Each tag becomes part of a podman argument.
	for _, tag := range tags {
		if !tagRegexp.MatchString(tag) {
			return nil, fmt.Errorf("repository %s lists the invalid tag %q", repo, tag)
		}
	}

	slices.Sort(tags)

	return slices.Compact(tags), nil
}

// tagRegexp is the tag grammar of image references. The exported regexp of
// the reference package is not anchored.
var tagRegexp = regexp.MustCompile(`^(?:` + reference.TagRegexp.String() + `)$`)
