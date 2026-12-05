package registrylayout_test

import (
	"slices"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/memfs"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
)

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
