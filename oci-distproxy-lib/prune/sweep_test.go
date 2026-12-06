package prune_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestApplyRefusalWrapsErrRefused(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)
			writeFile(t, st, "refset.json", []byte("{}"))
			before := snapshot(t, st)

			plan := prune.Plan{Blobs: []prune.Item{{Path: "/refset.json"}}}

			err := prune.Apply(t.Context(), st.open(t), plan)
			if !errors.Is(err, prune.ErrRefused) {
				t.Errorf("Apply = %v, want an error wrapping ErrRefused", err)
			}

			if !maps.Equal(snapshot(t, st), before) {
				t.Error("the refused Apply changed the store")
			}
		})
	}
}

func TestApplyDeleteFailureIsNoRefusal(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)
			blob := []byte("floating")
			p := c.blobPath(registrytest.Digest(blob))
			writeFile(t, st, p, blob)

			inner := failingDeleteDriver{st.open(t)}

			err := prune.Apply(t.Context(), inner, prune.Plan{Blobs: []prune.Item{item(p, blob)}})
			if err == nil || errors.Is(err, prune.ErrRefused) {
				t.Errorf("Apply = %v, want a delete error that does not wrap ErrRefused", err)
			}
		})
	}
}

// TestApplySweepsEmptyUploads checks that Apply removes the empty
// directories finished uploads leave below .uploads even when the plan
// lists nothing, and keeps a file below .uploads that is no upload file.
func TestApplySweepsEmptyUploads(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, true)
			f := pushFixture(t, baseUrl)

			stop()

			// A finished upload leaves its empty directories in a directory
			// store. A bucket keeps no directory without a key below it, so
			// the sweep has nothing to remove there.
			if st.dir != "" {
				entries, err := os.ReadDir(filepath.Join(st.dir, ".uploads", ubuntu))
				if err != nil || len(entries) != 0 {
					t.Fatalf("after the push: %v, %v, want an empty repository directory",
						entries, err)
				}
			} else if exists(t, st, ".uploads") {
				t.Fatal("after the push: .uploads exists in the bucket")
			}

			stray := ".uploads/keep/notes.txt"
			writeFile(t, st, stray, []byte("not an upload"))

			inner := st.open(t)

			plan, err := prune.NewPlan(t.Context(), inner, c.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			if len(plan.Blobs)+len(plan.Uploads)+len(plan.Temporary) != 0 {
				t.Fatalf("plan = %+v, want an empty plan", plan)
			}

			if err := prune.Apply(t.Context(), inner, plan); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if exists(t, st, ".uploads/docker.io") {
				t.Error("upload directories exist after Apply, want them gone")
			}

			if !exists(t, st, stray) {
				t.Error("stray file is gone after Apply, want it kept")
			}

			baseUrl, _ = startServer(t, st, c.layout, true)
			assertServes(t, baseUrl, f)
		})
	}
}

// failingDeleteDriver fails every Delete. The tests may run as root, which
// ignores the permission bits a read-only directory would rely on.
type failingDeleteDriver struct {
	storagedriver.StorageDriver
}

func (failingDeleteDriver) Delete(context.Context, string) error {
	return errors.New("delete failed")
}
