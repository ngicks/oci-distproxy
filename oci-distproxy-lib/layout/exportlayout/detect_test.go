package exportlayout_test

import (
	"context"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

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
			forEachStore(t, func(t *testing.T, st store) {
				inner := plant(t, st, tc.dirs, tc.files)

				got, ok, err := exportlayout.Detect(t.Context(), inner)
				if err != nil || got != tc.want || ok != tc.wantOk {
					t.Errorf("Detect = %q, %t, %v, want %q, %t, nil",
						got, ok, err, tc.want, tc.wantOk)
				}
			})
		})
	}
}

func TestDetectTwoLayouts(t *testing.T) { forEachStore(t, testDetectTwoLayouts) }

func testDetectTwoLayouts(t *testing.T, st store) {
	inner := plant(t, st, []string{"docker/registry/v2"}, []string{"refset.json"})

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

func TestDetectDoesNotList(t *testing.T) { forEachStore(t, testDetectDoesNotList) }

func testDetectDoesNotList(t *testing.T, st store) {
	inner := noListDriver{plant(t, st, nil, []string{"refset.json"})}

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

// plant creates dirs and files in st and returns a new driver on it.
func plant(t *testing.T, st store, dirs, files []string) storagedriver.StorageDriver {
	t.Helper()

	for _, d := range dirs {
		makeDir(t, st, d)
	}

	for _, f := range files {
		writeFile(t, st, f, "{}")
	}

	return st.open(t)
}

// TestDetectSiblingPrefixes checks that a store in a bucket sees only the
// keys below its own prefix, also where the prefix of another store starts
// with the same characters.
func TestDetectSiblingPrefixes(t *testing.T) {
	svc := s3.Get(t)
	bucket := svc.NewBucket(t)

	plant(t, s3StoreAt(svc, bucket, "stores/ab"), []string{"docker/registry/v2/blobs"}, nil)
	plant(t, s3StoreAt(svc, bucket, "stores/a-refs"), nil, []string{"x"})
	flat := plant(t, s3StoreAt(svc, bucket, "stores/a"), nil, []string{"refset.json"})

	got, ok, err := exportlayout.Detect(t.Context(), flat)
	if err != nil || !ok || got != exportlayout.Flat {
		t.Errorf("Detect = %q, %t, %v, want flat", got, ok, err)
	}
}
