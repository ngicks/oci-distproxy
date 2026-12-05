package registrylayout_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/memfs"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/referrers"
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

// drivers opens each driver inside its own subtest. The s3 driver skips in
// short mode and when versitygw cannot start, and the skip then reaches its
// subtest only.
func drivers() map[string]func(t *testing.T) storagedriver.StorageDriver {
	return map[string]func(t *testing.T) storagedriver.StorageDriver{
		"osfs": func(t *testing.T) storagedriver.StorageDriver {
			return newOsDriver(t, t.TempDir())
		},
		"memfs": func(*testing.T) storagedriver.StorageDriver {
			return vrootdriver.New(memfs.New("mem"))
		},
		"s3": func(t *testing.T) storagedriver.StorageDriver {
			svc := s3.Get(t)
			return svc.Driver(t, svc.NewBucket(t), "stores/a")
		},
	}
}

func newOsDriver(t *testing.T, dir string) *vrootdriver.Driver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}

// putManifest writes body the way the registry stores a pushed manifest: a
// blob in the shared blob store and a revision link in the repository.
func putManifest(
	t *testing.T,
	driver storagedriver.StorageDriver,
	repo, body string,
) digest.Digest {
	t.Helper()

	ctx := t.Context()
	dgst := digest.FromString(body)
	hex := dgst.Encoded()

	blob := "/docker/registry/v2/blobs/sha256/" + hex[:2] + "/" + hex + "/data"
	if err := driver.PutContent(ctx, blob, []byte(body)); err != nil {
		t.Fatalf("put blob: %v", err)
	}

	link := "/docker/registry/v2/repositories/" + repo + "/_manifests/revisions/sha256/" + hex +
		"/link"
	if err := driver.PutContent(ctx, link, []byte(dgst.String())); err != nil {
		t.Fatalf("put revision link: %v", err)
	}

	return dgst
}

func assertReferrers(
	t *testing.T,
	store *registrylayout.Store,
	repo string,
	subject digest.Digest,
	want ...digest.Digest,
) {
	t.Helper()

	got, err := store.Referrers(t.Context(), repo, subject)
	if err != nil {
		t.Fatalf("Referrers %s@%s: %v", repo, subject, err)
	}

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("Referrers %s@%s: %v, want %v", repo, subject, got, want)
	}
}
