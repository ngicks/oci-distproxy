package distproxy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStoreTagRefsRefusesInvalidTag(t *testing.T) {
	for _, tag := range []string{
		"-x", "--signature-policy=x", "a b", "x@sha256:" + hex64, ".hidden",
	} {
		t.Run(tag, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store.Dir = taggedStore(t, "modified-oci")
			cfg.Store.Layout = "modified-oci"

			// The modified-oci layout lists the tags of a repository by the
			// names of their directories, so a hand-made directory adds a tag
			// that the registry would never store.
			tags := filepath.Join(cfg.Store.Dir, "refs", "ghcr.io", "o", "b", "_tag")
			if err := os.CopyFS(
				filepath.Join(tags, tag),
				os.DirFS(filepath.Join(tags, "x")),
			); err != nil {
				t.Fatal(err)
			}

			sess := startTestSession(t, cfg, SessionOption{ReadOnly: true})

			refs, err := storeTagRefs(t.Context(), sess.Handler())
			if err == nil || !strings.Contains(err.Error(), tag) {
				t.Errorf("storeTagRefs = %q, %v; want an error naming %q", refs, err, tag)
			}

			refs, err = expandAllTags(
				t.Context(),
				sess.Handler(),
				[]imageRef{mustImageRef(t, "ghcr.io/o/b")},
			)
			if err == nil || !strings.Contains(err.Error(), tag) {
				t.Errorf("expandAllTags = %q, %v; want an error naming %q", refs, err, tag)
			}
		})
	}
}

func TestTakeAllTags(t *testing.T) {
	for _, tc := range []struct {
		options []string
		rest    []string
		allTags bool
	}{
		{[]string{"--quiet"}, []string{"--quiet"}, false},
		{[]string{"-a", "--quiet"}, []string{"--quiet"}, true},
		{[]string{"--all-tags"}, []string{}, true},
		{[]string{"--all-tags=1"}, []string{}, true},
		{[]string{"--all-tags=TRUE"}, []string{}, true},
		{[]string{"--all-tags", "--all-tags=f"}, []string{}, false},
		{[]string{"--all-tags=0", "-a"}, []string{}, true},
		{[]string{"--all-tags=maybe"}, []string{"--all-tags=maybe"}, false},
	} {
		rest, allTags := takeAllTags(tc.options)
		if !slices.Equal(rest, tc.rest) || allTags != tc.allTags {
			t.Errorf("takeAllTags(%q) = %q, %t; want %q, %t",
				tc.options, rest, allTags, tc.rest, tc.allTags)
		}
	}
}

func mustImageRef(t *testing.T, ref string) imageRef {
	t.Helper()

	r, err := parseImageRef(ref)
	if err != nil {
		t.Fatal(err)
	}

	return r
}
