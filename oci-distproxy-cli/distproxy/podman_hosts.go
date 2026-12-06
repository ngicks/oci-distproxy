package distproxy

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/distribution/reference"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/hostalias"
)

// catalogPageSize is the largest page the catalog of the lib server returns.
const catalogPageSize = 1000

// storeHosts lists the registry hosts of the repositories that h serves, by
// the catalog of h and without a network round trip.
//
// The store names a registry host with a port by its alias, such as
// registry.corp_5000, and storeHosts returns the real host,
// registry.corp:5000. A repository whose name starts with no registry host
// is skipped. podman expands such a name, library/ubuntu for one, to
// docker.io/library/ubuntu, and asks the redirected registry for the
// expanded name, so the repository is out of reach under its own name
// anyway.
func storeHosts(ctx context.Context, h http.Handler) ([]string, error) {
	repos, err := storeRepositories(ctx, h)
	if err != nil {
		return nil, err
	}

	var hosts []string

	for _, repo := range repos {
		if _, host, ok := podmanRepository(repo); ok {
			hosts = append(hosts, host)
		}
	}

	slices.Sort(hosts)

	return slices.Compact(hosts), nil
}

// storeRepositories lists the repositories that h serves, following the
// pages of the catalog of h.
func storeRepositories(ctx context.Context, h http.Handler) ([]string, error) {
	var (
		repos []string
		last  string
	)

	for {
		page, next, err := catalogPage(ctx, h, last)
		if err != nil {
			return nil, err
		}

		repos = append(repos, page...)

		if !next {
			return repos, nil
		}

		// A page that ends where the last one ended would repeat forever.
		// The check compares for equality only: the catalog orders names
		// component by component, which differs from the byte order of Go
		// strings.
		if len(page) == 0 || page[len(page)-1] == last {
			return nil, fmt.Errorf("catalog page after %q does not advance", last)
		}

		last = page[len(page)-1]
	}
}

// catalogResponse is the body of GET /v2/_catalog.
type catalogResponse struct {
	Repositories []string `json:"repositories"`
}

// catalogPage returns the page of the catalog after last and whether a
// next page follows.
func catalogPage(ctx context.Context, h http.Handler, last string) ([]string, bool, error) {
	q := url.Values{"n": {fmt.Sprint(catalogPageSize)}}
	if last != "" {
		q.Set("last", last)
	}

	var body catalogResponse

	_, header, err := getJson(ctx, h, "/v2/_catalog", q, &body)
	if err != nil {
		return nil, false, err
	}

	// The registry sets a Link header with rel="next" when more names follow.
	return body.Repositories, header.Get("Link") != "", nil
}

// podmanRepository returns the name under which podman reaches the stored
// repository repo, and the registry host of that name. It reads the first
// component of repo with hostalias.Host. A name that podman would rewrite,
// such as index.docker.io/x, gives no host either.
func podmanRepository(repo string) (name, host string, ok bool) {
	component, rest, found := strings.Cut(repo, "/")
	if !found {
		return "", "", false
	}

	host, ok = hostalias.Host(component)
	if !ok {
		return "", "", false
	}

	name = host + "/" + rest

	named, err := reference.ParseNormalizedNamed(name)
	if err != nil || reference.Domain(named) != host {
		return "", "", false
	}

	return name, host, true
}
