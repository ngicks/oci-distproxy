package registrylayout_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/referrers"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/writeonce"
)

var (
	_ referrers.Index          = (*registrylayout.Store)(nil)
	_ referrers.ManifestReader = (*registrylayout.Store)(nil)
	_ writeonce.TagResolver    = (*registrylayout.Store)(nil)
)

const repo = "docker.io/library/ubuntu"

var (
	subject   = digest.FromString("subject")
	referrerA = digest.FromString("referrer a")
	referrerB = digest.FromString("referrer b")
)

func TestStoreReferrers(t *testing.T) {
	for name, open := range drivers() {
		t.Run(name, func(t *testing.T) {
			driver := open(t)
			ctx := t.Context()
			store := registrylayout.New(driver)

			assertReferrers(t, store, repo, subject)

			for _, r := range []digest.Digest{referrerA, referrerB, referrerA} {
				if err := store.AddReferrer(ctx, repo, subject, r); err != nil {
					t.Fatalf("AddReferrer %s: %v", r, err)
				}
			}

			assertReferrers(t, store, repo, subject, referrerA, referrerB)
			assertReferrers(t, store, "docker.io/library/other", subject)
			assertReferrers(t, store, repo, referrerA)

			for range 2 {
				if err := store.RemoveReferrer(ctx, repo, subject, referrerA); err != nil {
					t.Fatalf("RemoveReferrer: %v", err)
				}
			}

			assertReferrers(t, store, repo, subject, referrerB)
		})
	}
}

func TestStoreReferrerLinkOnDisk(t *testing.T) {
	dir := t.TempDir()
	store := registrylayout.New(newOsDriver(t, dir))

	if err := store.AddReferrer(t.Context(), repo, subject, referrerA); err != nil {
		t.Fatalf("AddReferrer: %v", err)
	}

	link := filepath.Join(
		dir, "docker", "registry", "v2", "repositories", "docker.io", "library", "ubuntu",
		"_referrers", "sha256", subject.Encoded(), "sha256", referrerA.Encoded(), "link",
	)

	b, err := os.ReadFile(link)
	if err != nil {
		t.Fatalf("read link: %v", err)
	}

	if string(b) != referrerA.String() {
		t.Errorf("link content %q, want %q", b, referrerA)
	}

	if err := store.RemoveReferrer(t.Context(), repo, subject, referrerA); err != nil {
		t.Fatalf("RemoveReferrer: %v", err)
	}

	if _, err := os.Stat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat link after remove: %v, want not exist", err)
	}
}

func TestStoreAddReferrerKeepsExistingLink(t *testing.T) {
	dir := t.TempDir()
	store := registrylayout.New(newOsDriver(t, dir))

	if err := store.AddReferrer(t.Context(), repo, subject, referrerA); err != nil {
		t.Fatalf("AddReferrer: %v", err)
	}

	link := filepath.Join(
		dir, "docker", "registry", "v2", "repositories", "docker.io", "library", "ubuntu",
		"_referrers", "sha256", subject.Encoded(), "sha256", referrerA.Encoded(), "link",
	)

	// The past modification time makes any rewrite show up regardless of
	// the clock granularity of the file system.
	past := time.Unix(0, 0)
	if err := os.Chtimes(link, past, past); err != nil {
		t.Fatalf("Chtimes link: %v", err)
	}

	before, err := os.Stat(link)
	if err != nil {
		t.Fatalf("stat link: %v", err)
	}

	if err := store.AddReferrer(t.Context(), repo, subject, referrerA); err != nil {
		t.Fatalf("second AddReferrer: %v", err)
	}

	after, err := os.Stat(link)
	if err != nil {
		t.Fatalf("stat link: %v", err)
	}

	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("second AddReferrer rewrote the link")
	}
}

func TestStoreResolveTag(t *testing.T) {
	for name, open := range drivers() {
		t.Run(name, func(t *testing.T) {
			driver := open(t)
			ctx := t.Context()
			store := registrylayout.New(driver)
			dgst := digest.FromString("manifest")

			link := "/docker/registry/v2/repositories/" + repo + "/_manifests/tags/24.04/current/link"
			if err := driver.PutContent(ctx, link, []byte(dgst.String())); err != nil {
				t.Fatalf("put tag link: %v", err)
			}

			got, found, err := store.ResolveTag(ctx, repo, "24.04")
			if err != nil || !found || got != dgst {
				t.Errorf("ResolveTag 24.04: %q %t %v, want %q true nil", got, found, err, dgst)
			}

			for _, c := range []struct{ repo, tag string }{
				{repo, "missing"},
				{"docker.io/library/other", "24.04"},
			} {
				got, found, err := store.ResolveTag(ctx, c.repo, c.tag)
				if err != nil || found {
					t.Errorf(
						"ResolveTag %s:%s: %q %t %v, want not found",
						c.repo,
						c.tag,
						got,
						found,
						err,
					)
				}
			}
		})
	}
}

func TestStoreResolveTagRejectsInvalidInput(t *testing.T) {
	store := registrylayout.New(newOsDriver(t, t.TempDir()))

	for _, c := range []struct{ repo, tag string }{
		{repo, ".."},
		{repo, "a/b"},
		{repo, ""},
		{repo, "sha256:abc"},
		{"../escape", "v1"},
	} {
		if _, _, err := store.ResolveTag(t.Context(), c.repo, c.tag); err == nil {
			t.Errorf("ResolveTag %q:%q: expected an error, got nil", c.repo, c.tag)
		}
	}
}

func TestStoreReadManifest(t *testing.T) {
	for name, open := range drivers() {
		t.Run(name, func(t *testing.T) {
			driver := open(t)
			ctx := t.Context()
			store := registrylayout.New(driver)

			cases := []struct {
				body          string
				wantMediaType string
			}{
				{`{"mediaType":"application/vnd.docker.distribution.manifest.v2+json"}`,
					"application/vnd.docker.distribution.manifest.v2+json"},
				{`{"schemaVersion":2,"manifests":[]}`, "application/vnd.oci.image.index.v1+json"},
				{`{"schemaVersion":2,"config":{},"layers":[]}`,
					"application/vnd.oci.image.manifest.v1+json"},
			}

			for _, c := range cases {
				dgst := putManifest(t, driver, repo, c.body)

				mediaType, body, err := store.ReadManifest(ctx, repo, dgst)
				if err != nil {
					t.Fatalf("ReadManifest %s: %v", c.body, err)
				}

				if mediaType != c.wantMediaType {
					t.Errorf(
						"ReadManifest %s: media type %q, want %q",
						c.body,
						mediaType,
						c.wantMediaType,
					)
				}

				if string(body) != c.body {
					t.Errorf("ReadManifest: body %q, want %q", body, c.body)
				}
			}
		})
	}
}

func TestStoreReadManifestNotFound(t *testing.T) {
	driver := newOsDriver(t, t.TempDir())
	store := registrylayout.New(driver)
	dgst := putManifest(t, driver, repo, `{"schemaVersion":2}`)

	for _, c := range []struct {
		repo string
		dgst digest.Digest
	}{
		// The blob exists, but only repo links it.
		{"docker.io/library/other", dgst},
		{repo, digest.FromString("missing")},
	} {
		_, _, err := store.ReadManifest(t.Context(), c.repo, c.dgst)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("ReadManifest %s@%s: error %v, want fs.ErrNotExist", c.repo, c.dgst, err)
		}
	}
}

func TestStoreReadManifestLimited(t *testing.T) {
	for name, open := range drivers() {
		t.Run(name, func(t *testing.T) {
			driver := open(t)
			ctx := t.Context()
			store := registrylayout.New(driver)

			// The body is no manifest, and ReadManifestLimited does not parse it.
			body := "not json"
			dgst := putManifest(t, driver, repo, body)

			got, err := store.ReadManifestLimited(ctx, repo, dgst, int64(len(body)))
			if err != nil || string(got) != body {
				t.Errorf("ReadManifestLimited = %q, %v; want %q", got, err, body)
			}

			_, err = store.ReadManifestLimited(ctx, repo, dgst, int64(len(body))-1)
			if !errors.Is(err, simplesigning.ErrManifestTooLarge) {
				t.Errorf("ReadManifestLimited above the limit: %v, want ErrManifestTooLarge", err)
			}

			_, err = store.ReadManifestLimited(ctx, "docker.io/library/other", dgst, 1<<10)
			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("ReadManifestLimited of another repository: %v, want fs.ErrNotExist", err)
			}
		})
	}
}

func TestStoreRejectsInvalidInput(t *testing.T) {
	ctx := t.Context()
	store := registrylayout.New(newOsDriver(t, t.TempDir()))

	for _, name := range []string{"../escape", "a/Upper", ""} {
		if err := store.AddReferrer(ctx, name, subject, referrerA); err == nil {
			t.Errorf("AddReferrer repo %q: expected an error, got nil", name)
		}
	}

	if err := store.AddReferrer(ctx, repo, "sha256:../../x", referrerA); err == nil {
		t.Error("AddReferrer with a malformed subject: expected an error, got nil")
	}

	if _, _, err := store.ReadManifest(ctx, repo, "sha256:zz"); err == nil ||
		errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadManifest with a malformed digest: error %v, want a non not-found error", err)
	}
}
