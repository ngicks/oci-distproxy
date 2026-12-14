package distproxy

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

const otherRepo = "ghcr.io/owner/interrupted"

var (
	interruptedConfig = []byte(`{"interrupted":"config"}`)
	interruptedLayer  = []byte("interrupted layer")
	plantedUpload     = []byte("planted upload")
)

// blobPaths names the pool blob of a digest in each export layout.
var blobPaths = map[string]func(dgst string) string{
	"modified-oci": func(dgst string) string {
		return "/blobs/" + strings.Replace(dgst, ":", "/", 1)
	},
	"flat": func(dgst string) string { return "/" + strings.Replace(dgst, ":", "_", 1) },
}

func TestPrune(t *testing.T) {
	for layout, blobPath := range blobPaths {
		t.Run(layout, func(t *testing.T) {
			dir := pushedStore(t, layout)
			interruptPush(t, dir, layout, true)

			want := prune.Plan{
				Blobs: sortedItems(
					prune.Item{
						Path: blobPath(digest(interruptedConfig)),
						Size: int64(len(interruptedConfig)),
					},
					prune.Item{
						Path: blobPath(digest(interruptedLayer)),
						Size: int64(len(interruptedLayer)),
					},
				),
				Uploads: []prune.Item{
					{Path: "/.uploads/x/y/data", Size: int64(len(plantedUpload))},
				},
			}

			cfg := StoreConfig{Dir: dir, Layout: layout}
			before := listTree(t, dir)

			res, err := Prune(t.Context(), cfg, false, nil)
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}

			if !reflect.DeepEqual(res, PruneResult{Plan: want, Outcome: PruneReported}) {
				t.Errorf("Prune = %+v, want the plan %+v reported", res, want)
			}

			if !maps.Equal(listTree(t, dir), before) {
				t.Error("Prune without yes changed the store")
			}

			res, err = Prune(t.Context(), cfg, true, nil)
			if err != nil {
				t.Fatalf("Prune with yes: %v", err)
			}

			if !reflect.DeepEqual(res, PruneResult{Plan: want, Outcome: PruneRemoved}) {
				t.Errorf("Prune with yes = %+v, want the plan %+v removed", res, want)
			}

			for _, it := range append(want.Blobs, want.Uploads...) {
				if _, ok := listTree(t, dir)[strings.TrimPrefix(it.Path, "/")]; ok {
					t.Errorf("%s is left after Prune with yes", it.Path)
				}
			}

			res, err = Prune(t.Context(), cfg, true, nil)
			if err != nil || !reflect.DeepEqual(res.Plan, prune.Plan{}) {
				t.Errorf("second Prune = %+v, %v, want an empty plan", res, err)
			}

			assertServesTestImage(t, dir, layout)
		})
	}
}

func TestPruneInterruptedFirstPush(t *testing.T) {
	for layout, blobPath := range blobPaths {
		t.Run(layout, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "store")
			interruptPush(t, dir, layout, false)

			cfg := StoreConfig{Dir: dir, Layout: layout}

			res, err := Prune(t.Context(), cfg, true, nil)
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}

			want := sortedItems(
				prune.Item{
					Path: blobPath(digest(interruptedConfig)),
					Size: int64(len(interruptedConfig)),
				},
				prune.Item{
					Path: blobPath(digest(interruptedLayer)),
					Size: int64(len(interruptedLayer)),
				},
			)
			if res.Outcome != PruneRemoved || !reflect.DeepEqual(res.Plan.Blobs, want) {
				t.Errorf("Prune = %+v, want the blobs %v removed", res, want)
			}

			for p := range listTree(t, dir) {
				if !strings.HasSuffix(p, "/") {
					t.Errorf("file %s is left after Prune with yes", p)
				}
			}
		})
	}
}

func TestPruneRefuses(t *testing.T) {
	flat := pushedStore(t, "flat")
	registry := pushedStore(t, "registry")
	missing := filepath.Join(t.TempDir(), "missing")

	for _, tc := range []struct {
		name string
		cfg  StoreConfig
		want []string
	}{
		{
			name: "registry layout",
			cfg:  StoreConfig{Dir: flat, Layout: DefaultConfig().Store.Layout},
			want: []string{`"registry"`, `"modified-oci"`, `"flat"`, "--layout"},
		},
		{"tar", StoreConfig{Tar: "store.tar", Layout: "flat"}, []string{"--tar is set", "--dir"}},
		{
			name: "dir and tar",
			cfg:  StoreConfig{Dir: flat, Tar: "store.tar", Layout: "flat"},
			want: []string{"--tar is set"},
		},
		{"url", StoreConfig{Url: "http://h/", Layout: "flat"}, []string{"--url is set", "--dir"}},
		{"ssh", StoreConfig{Ssh: "host:/srv", Layout: "flat"}, []string{"--ssh is set", "--dir"}},
		{
			name: "url-write",
			cfg:  StoreConfig{Dir: flat, UrlWrite: true, Layout: "flat"},
			want: []string{"--url-write is set", "--dir"},
		},
		{
			name: "stage-dir",
			cfg:  StoreConfig{Dir: flat, StageDir: "stage", Layout: "flat"},
			want: []string{"--stage-dir is set", "--dir"},
		},
		{"no store", StoreConfig{Layout: "flat"}, []string{"--dir"}},
		{"missing directory", StoreConfig{Dir: missing, Layout: "flat"}, []string{missing}},
		{
			name: "layout mismatch",
			cfg:  StoreConfig{Dir: flat, Layout: "modified-oci"},
			want: []string{flat, `"flat"`, `"modified-oci"`, "--layout flat"},
		},
		{
			name: "registry store",
			cfg:  StoreConfig{Dir: registry, Layout: "flat"},
			want: []string{registry, `"registry"`, "prune does not handle"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before map[string]string
			if tc.cfg.Dir != "" && tc.cfg.Dir != missing {
				before = listTree(t, tc.cfg.Dir)
			}

			_, err := Prune(t.Context(), tc.cfg, true, nil)
			if err == nil {
				t.Fatal("Prune = nil, want an error")
			}

			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}

			if before != nil && !maps.Equal(listTree(t, tc.cfg.Dir), before) {
				t.Error("the refused Prune changed the store")
			}

			if _, err := os.Stat(missing); err == nil {
				t.Error("Prune created the missing store directory")
			}
		})
	}
}

func TestPruneRefusalOfPlan(t *testing.T) {
	dir := pushedStore(t, "modified-oci")

	future := filepath.Join(dir, "refs", filepath.FromSlash(testRepo), "_future", "x")
	if err := os.MkdirAll(future, 0o755); err != nil {
		t.Fatal(err)
	}

	before := listTree(t, dir)

	_, err := Prune(t.Context(), StoreConfig{Dir: dir, Layout: "modified-oci"}, true, nil)
	if err == nil || !strings.Contains(err.Error(), dir) ||
		!strings.Contains(err.Error(), "nothing changed") ||
		!strings.Contains(err.Error(), "_future") {
		t.Errorf("Prune = %v, want a refusal naming the store and _future", err)
	}

	if !maps.Equal(listTree(t, dir), before) {
		t.Error("the refused Prune changed the store")
	}
}
