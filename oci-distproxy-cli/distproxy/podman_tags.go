package distproxy

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
)

// tagsPageSize is the page size the wrapper asks the tag list for.
const tagsPageSize = 1000

// storeTagRefs returns <repository>:<tag> for every tag of every repository
// that h serves, sorted. A repository whose name starts with no registry
// host is skipped, because podman would pull it under another name. A
// manifest without a tag gives no ref.
func storeTagRefs(ctx context.Context, h http.Handler) ([]string, error) {
	repos, err := storeRepositories(ctx, h)
	if err != nil {
		return nil, err
	}

	var refs []string

	for _, repo := range repos {
		if _, ok := repositoryHost(repo); !ok {
			continue
		}

		tags, err := repositoryTags(ctx, h, repo)
		if err != nil {
			return nil, err
		}

		for _, tag := range tags {
			refs = append(refs, repo+":"+tag)
		}
	}

	slices.Sort(refs)

	return refs, nil
}

// expandAllTags replaces every ref, a repository without tag and digest, by
// <repository>:<tag> for every tag of the repository that h serves.
func expandAllTags(ctx context.Context, h http.Handler, refs []imageRef) ([]string, error) {
	var expanded []string

	for _, ref := range refs {
		tags, err := repositoryTags(ctx, h, ref.repository())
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
func repositoryTags(ctx context.Context, h http.Handler, repo string) ([]string, error) {
	var (
		tags []string
		last string
	)

	for {
		q := url.Values{"n": {fmt.Sprint(tagsPageSize)}}
		if last != "" {
			q.Set("last", last)
		}

		path := "/v2/" + repo + "/tags/list"

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code == http.StatusNotFound {
			return nil, nil
		}

		if rec.Code != http.StatusOK {
			return nil, fmt.Errorf(
				"GET %s: status %d: %s", path, rec.Code, strings.TrimSpace(rec.Body.String()),
			)
		}

		var body tagsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			return nil, fmt.Errorf("GET %s: %w", path, err)
		}

		tags = append(tags, body.Tags...)

		// The registry sets a Link header with rel="next" when more tags
		// follow.
		if rec.Header().Get("Link") == "" {
			break
		}

		if len(body.Tags) == 0 || body.Tags[len(body.Tags)-1] == last {
			return nil, fmt.Errorf("GET %s: page after %q does not advance", path, last)
		}

		last = body.Tags[len(body.Tags)-1]
	}

	slices.Sort(tags)

	return slices.Compact(tags), nil
}
