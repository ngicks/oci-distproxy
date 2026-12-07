package registrylayout_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
)

func TestStoreReadBlob(t *testing.T) {
	for name, open := range drivers() {
		t.Run(name, func(t *testing.T) {
			driver := open(t)
			ctx := t.Context()
			store := registrylayout.New(driver)

			content := "signature bytes"
			dgst := digest.FromString(content)
			hex := dgst.Encoded()

			blob := "/docker/registry/v2/blobs/sha256/" + hex[:2] + "/" + hex + "/data"
			if err := driver.PutContent(ctx, blob, []byte(content)); err != nil {
				t.Fatal(err)
			}

			// The blob store holds the blob, and no repository links it yet.
			if _, err := store.ReadBlob(ctx, repo, dgst, 1<<10); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("ReadBlob without a layer link: %v, want fs.ErrNotExist", err)
			}

			link := "/docker/registry/v2/repositories/" + repo + "/_layers/sha256/" + hex + "/link"
			if err := driver.PutContent(ctx, link, []byte(dgst.String())); err != nil {
				t.Fatal(err)
			}

			got, err := store.ReadBlob(ctx, repo, dgst, int64(len(content)))
			if err != nil || string(got) != content {
				t.Errorf("ReadBlob = %q, %v; want %q", got, err, content)
			}

			_, err = store.ReadBlob(ctx, repo, dgst, int64(len(content))-1)
			if err == nil || errors.Is(err, fs.ErrNotExist) ||
				!strings.Contains(err.Error(), "above") {
				t.Errorf("ReadBlob above the limit: %v, want a size error", err)
			}

			if _, err := store.ReadBlob(
				ctx, "docker.io/library/other", dgst, 1<<10,
			); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("ReadBlob of another repository: %v, want fs.ErrNotExist", err)
			}

			if _, err := store.ReadBlob(ctx, "../x", dgst, 1<<10); err == nil {
				t.Error("ReadBlob of an invalid repository name: no error")
			}
		})
	}
}
