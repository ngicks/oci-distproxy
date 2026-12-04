package exportlayout_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dirs   []string
		files  []string
		want   exportlayout.Layout
		wantOk bool
	}{
		{name: "empty"},
		{name: "uploads only", dirs: []string{".uploads/docker.io/library/ubuntu/x"}},
		{
			name:   "registry",
			dirs:   []string{"docker/registry/v2/blobs"},
			want:   exportlayout.Registry,
			wantOk: true,
		},
		{
			name:   "modified-oci with refs and blobs",
			dirs:   []string{"refs/a/_tag/v1", "blobs/sha256"},
			want:   exportlayout.ModifiedOci,
			wantOk: true,
		},
		{
			name:   "modified-oci with blobs only",
			dirs:   []string{"blobs/sha256", ".uploads"},
			want:   exportlayout.ModifiedOci,
			wantOk: true,
		},
		{
			name:   "flat",
			files:  []string{"refset.json", "sha256_00"},
			want:   exportlayout.Flat,
			wantOk: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := newStore(t, tc.dirs, tc.files)

			got, ok, err := exportlayout.Detect(t.Context(), inner)
			if err != nil || got != tc.want || ok != tc.wantOk {
				t.Errorf("Detect = %q, %t, %v, want %q, %t, nil", got, ok, err, tc.want, tc.wantOk)
			}
		})
	}
}

func TestDetectTwoLayouts(t *testing.T) {
	inner := newStore(t, []string{"docker/registry/v2"}, []string{"refset.json"})

	_, ok, err := exportlayout.Detect(t.Context(), inner)
	if err == nil || ok {
		t.Fatalf("Detect = %t, %v, want an error", ok, err)
	}

	for _, want := range []string{"registry", "flat"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

func TestDetectDoesNotList(t *testing.T) {
	inner := noListDriver{newStore(t, nil, []string{"refset.json"})}

	got, ok, err := exportlayout.Detect(t.Context(), inner)
	if err != nil || !ok || got != exportlayout.Flat {
		t.Errorf("Detect = %q, %t, %v, want flat", got, ok, err)
	}
}

// noListDriver answers List and Walk with ErrUnsupportedMethod, as the
// read-only HTTP driver does.
type noListDriver struct {
	storagedriver.StorageDriver
}

func (noListDriver) List(context.Context, string) ([]string, error) {
	return nil, storagedriver.ErrUnsupportedMethod{}
}

func (noListDriver) Walk(
	context.Context,
	string,
	storagedriver.WalkFn,
	...func(*storagedriver.WalkOptions),
) error {
	return storagedriver.ErrUnsupportedMethod{}
}

func newStore(t *testing.T, dirs, files []string) storagedriver.StorageDriver {
	t.Helper()

	root := t.TempDir()

	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, f := range files {
		if err := os.WriteFile(
			filepath.Join(root, filepath.FromSlash(f)),
			[]byte("{}"),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	fsys, err := osfs.NewFs(root)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}
