package prune_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestNewPlanRefusesOtherLayouts(t *testing.T) {
	stores := map[exportlayout.Layout]string{}

	for _, c := range layoutCases {
		dir := t.TempDir()

		baseUrl, stop := startServer(t, dir, c.layout, true)
		pushFixture(t, baseUrl)
		stop()

		stores[c.layout] = dir
	}

	registryDir := t.TempDir()
	writeFile(t, registryDir, "docker/registry/v2/blobs/sha256/aa/x/data", []byte("x"))

	for _, tc := range []struct {
		name   string
		dir    string
		layout exportlayout.Layout
		want   string
	}{
		{"modified-oci as flat", stores[exportlayout.ModifiedOci], exportlayout.Flat, "/refs"},
		{"flat as modified-oci", stores[exportlayout.Flat], exportlayout.ModifiedOci, "/refset.json"},
		{"registry as flat", registryDir, exportlayout.Flat, "/docker/registry/v2"},
		{"registry as modified-oci", registryDir, exportlayout.ModifiedOci, "/docker/registry/v2"},
		{"registry layout", stores[exportlayout.Flat], exportlayout.Registry, "not supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertRefused(t, tc.dir, tc.layout, tc.want)
		})
	}
}

func TestNewPlanRefusesCorruptManifest(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
			f := pushFixture(t, baseUrl)

			stop()

			corrupt := c.blobPath(f.index.Images[0].ManifestDigest)
			writeFile(t, dir, corrupt, []byte("not json"))

			assertRefused(t, dir, c.layout, corrupt)
		})
	}
}

func TestNewPlanRefusesUnknownRefDirectory(t *testing.T) {
	dir := t.TempDir()

	baseUrl, stop := startServer(t, dir, exportlayout.ModifiedOci, true)
	pushFixture(t, baseUrl)
	stop()

	writeFile(t, dir, "refs/"+ubuntu+"/_future/x/index.json", []byte("{}"))

	assertRefused(t, dir, exportlayout.ModifiedOci, "_future")
}

func TestNewPlanRefusesRefNameOutsideAlphabet(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"tag", "refs/" + ubuntu + "/_tag/solo", "refs/" + ubuntu + "/_tag/so+lo"},
		{"repository", "refs/" + ubuntu, "refs/docker.io/library/ubu+ntu"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, exportlayout.ModifiedOci, true)
			pushFixture(t, baseUrl)
			stop()

			err := os.Rename(
				filepath.Join(dir, filepath.FromSlash(tc.from)),
				filepath.Join(dir, filepath.FromSlash(tc.to)),
			)
			if err != nil {
				t.Fatal(err)
			}

			assertRefused(t, dir, exportlayout.ModifiedOci, "+")
		})
	}
}

func TestNewPlanRefusesRefSetDirectory(t *testing.T) {
	dir := t.TempDir()

	baseUrl, stop := startServer(t, dir, exportlayout.Flat, true)
	pushFixture(t, baseUrl)
	stop()

	if err := os.Remove(filepath.Join(dir, "refset.json")); err != nil {
		t.Fatal(err)
	}

	writeFile(t, dir, "refset.json/x", []byte("x"))

	assertRefused(t, dir, exportlayout.Flat, "/refset.json")
}

func TestNewPlanNeedsList(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			inner := noListDriver{newDriver(t, t.TempDir())}

			_, err := prune.NewPlan(t.Context(), inner, c.layout)
			if _, ok := errors.AsType[storagedriver.ErrUnsupportedMethod](err); !ok ||
				!strings.Contains(err.Error(), "directory") {
				t.Errorf("NewPlan: %v, want an error that prune needs a directory", err)
			}
		})
	}
}

func TestApplyRefusesItemsOutsideItsArea(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
			f := pushFixture(t, baseUrl)

			floating := []byte("floating")
			registrytest.PushBlob(t, baseUrl, ubuntu, floating)
			stop()

			valid := item(c.blobPath(registrytest.Digest(floating)), floating)
			tagDir := "/refs/" + ubuntu + "/_tag/24.04"
			solo := c.blobPath(f.solo.ManifestDigest)

			for _, tc := range []struct {
				name string
				plan prune.Plan
			}{
				{"refset.json as blob", prune.Plan{Blobs: []prune.Item{{Path: "/refset.json"}}}},
				{"index.json as temporary", prune.Plan{
					Temporary: []prune.Item{{Path: tagDir + "/index.json"}},
				}},
				{"committed oci-layout", prune.Plan{
					Temporary: []prune.Item{{Path: tagDir + "/oci-layout"}},
				}},
				{"relative path", prune.Plan{Uploads: []prune.Item{{Path: "../x"}}}},
				{"escaping upload", prune.Plan{Uploads: []prune.Item{{Path: "/.uploads/../refs"}}}},
				{"blob as upload", prune.Plan{Uploads: []prune.Item{{Path: solo}}}},
				{"blob as temporary", prune.Plan{Temporary: []prune.Item{{Path: solo}}}},
				{"unclean blob", prune.Plan{Blobs: []prune.Item{{Path: "/x/.." + solo}}}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					// A flat store has no ref directory, so the oci-layout item
					// names a path that is already gone.
					if tc.name == "committed oci-layout" && c.layout == exportlayout.Flat {
						t.Skip("no ref directories in a flat store")
					}

					tc.plan.Blobs = append([]prune.Item{valid}, tc.plan.Blobs...)
					before := snapshot(t, dir)

					if err := prune.Apply(t.Context(), newDriver(t, dir), tc.plan); err == nil {
						t.Errorf("Apply(%+v) succeeded, want an error", tc.plan)
					}

					if !maps.Equal(snapshot(t, dir), before) {
						t.Errorf("Apply(%+v) changed the store", tc.plan)
					}
				})
			}
		})
	}
}

func TestApplyTakesGonePaths(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			plan := prune.Plan{
				Blobs:     []prune.Item{{Path: c.blobPath(registrytest.Digest([]byte("gone")))}},
				Uploads:   []prune.Item{{Path: "/.uploads/x/y/data"}},
				Temporary: []prune.Item{{Path: "/refset.json" + tempSuffix}},
			}

			if err := prune.Apply(t.Context(), newDriver(t, t.TempDir()), plan); err != nil {
				t.Errorf("Apply: %v", err)
			}
		})
	}
}

func assertRefused(t *testing.T, dir string, layout exportlayout.Layout, want string) {
	t.Helper()

	before := snapshot(t, dir)

	_, err := prune.NewPlan(t.Context(), newDriver(t, dir), layout)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("NewPlan: %v, want an error naming %q", err, want)
	}

	if !maps.Equal(snapshot(t, dir), before) {
		t.Error("NewPlan changed the store")
	}
}

// noListDriver stands for a store that cannot list, such as one on a plain
// HTTP file server.
type noListDriver struct {
	storagedriver.StorageDriver
}

func (noListDriver) List(context.Context, string) ([]string, error) {
	return nil, storagedriver.ErrUnsupportedMethod{DriverName: "nolist"}
}

// TestNewPlanSymlinkBelowUploads checks a symbolic link below .uploads that
// points at the pool. The driver follows it, and the files it shows are no
// upload files, so the plan lists none of them.
func TestNewPlanSymlinkBelowUploads(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
			pushFixture(t, baseUrl)
			stop()

			target := "../blobs/sha256"
			if c.layout == exportlayout.Flat {
				target = "../refset.json"
			}

			if err := os.MkdirAll(filepath.Join(dir, ".uploads", "repo"), 0o755); err != nil {
				t.Fatal(err)
			}

			for _, link := range []string{"pool", "repo/id"} {
				err := os.Symlink(
					filepath.Join(strings.Repeat("../", strings.Count(link, "/")), target),
					filepath.Join(dir, ".uploads", filepath.FromSlash(link)),
				)
				if err != nil {
					t.Fatal(err)
				}
			}

			plan, err := prune.NewPlan(t.Context(), newDriver(t, dir), c.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			if len(plan.Uploads) != 0 {
				t.Errorf("Uploads = %v, want none", plan.Uploads)
			}
		})
	}
}
