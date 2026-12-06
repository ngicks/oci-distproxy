package distproxy

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestStoreHostsPages(t *testing.T) {
	var names []string
	for i := range 2500 {
		names = append(names, fmt.Sprintf("docker.io/r/%05d", i))
	}

	names = append(names, "ghcr.io/a/b", "library/plain", "localhost_5000/c", "zz.example_443/x")
	slices.Sort(names)

	var requests int

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++

		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil || n > catalogPageSize {
			http.Error(w, "bad n", http.StatusBadRequest)
			return
		}

		rest := names
		if last := r.URL.Query().Get("last"); last != "" {
			i, _ := slices.BinarySearch(names, last)
			rest = names[min(i+1, len(names)):]
		}

		page := rest[:min(n, len(rest))]
		if len(page) < len(rest) {
			w.Header().Set("Link", `</v2/_catalog?last=x&n=1000>; rel="next"`)
		}

		_ = json.MarshalWrite(w, catalogResponse{Repositories: page})
	})

	hosts, err := storeHosts(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"docker.io", "ghcr.io", "localhost:5000", "zz.example:443"}
	if !slices.Equal(hosts, want) {
		t.Errorf("storeHosts = %q, want %q", hosts, want)
	}

	if requests != 3 {
		t.Errorf("catalog requests = %d, want 3", requests)
	}
}

// TestStoreHostsComponentOrder pages through a catalog that orders names
// component by component, as the registry does. The last name of the first
// page sorts after the last name of the second page in byte order.
func TestStoreHostsComponentOrder(t *testing.T) {
	pages := map[string][]string{
		"":                    {"docker.io/foo/zz"},
		"docker.io/foo/zz":    {"docker.io/foo-bar/x"},
		"docker.io/foo-bar/x": {"ghcr.io/a/b"},
	}

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last := r.URL.Query().Get("last")
		if last != "docker.io/foo-bar/x" {
			w.Header().Set("Link", `</v2/_catalog?last=x&n=1000>; rel="next"`)
		}

		_ = json.MarshalWrite(w, catalogResponse{Repositories: pages[last]})
	})

	hosts, err := storeHosts(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"docker.io", "ghcr.io"}; !slices.Equal(hosts, want) {
		t.Errorf("storeHosts = %q, want %q", hosts, want)
	}
}

func TestStoreHostsStuckPage(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", `</v2/_catalog?last=a&n=1000>; rel="next"`)
		_ = json.MarshalWrite(w, catalogResponse{Repositories: []string{"docker.io/a"}})
	})

	_, err := storeHosts(t.Context(), h)
	if err == nil || !strings.Contains(err.Error(), "advance") {
		t.Errorf("storeHosts on a page that repeats = %v, want an error", err)
	}
}

func TestStoreHostsStatus(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "broken", http.StatusInternalServerError)
	})

	if _, err := storeHosts(t.Context(), h); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("storeHosts on a failing catalog = %v, want an error naming the status", err)
	}
}

func TestPodmanRepository(t *testing.T) {
	for repo, want := range map[string][2]string{
		"docker.io/library/ubuntu":    {"docker.io/library/ubuntu", "docker.io"},
		"docker.io/ubuntu":            {"docker.io/ubuntu", "docker.io"},
		"localhost/c":                 {"localhost/c", "localhost"},
		"localhost_5000/c":            {"localhost:5000/c", "localhost:5000"},
		"10.0.0.1_5000/x":             {"10.0.0.1:5000/x", "10.0.0.1:5000"},
		"registry.corp_5000/team/app": {"registry.corp:5000/team/app", "registry.corp:5000"},
		"library/ubuntu":              {},
		"registry/x":                  {},
		"ubuntu":                      {},
		"my_org/app":                  {},
		"a_b_5000/app":                {},
		"registry.corp_05000/x":       {},
		"registry.corp_70000/x":       {},
		"index.docker.io/x":           {},
	} {
		name, host, ok := podmanRepository(repo)
		if ok != (want[1] != "") || name != want[0] || host != want[1] {
			t.Errorf("podmanRepository(%q) = %q, %q, %t; want %q", repo, name, host, ok, want)
		}
	}
}
