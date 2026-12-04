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
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "refset.json", []byte("{}"))
			before := snapshot(t, dir)

			plan := prune.Plan{Blobs: []prune.Item{{Path: "/refset.json"}}}

			err := prune.Apply(t.Context(), newDriver(t, dir), plan)
			if !errors.Is(err, prune.ErrRefused) {
				t.Errorf("Apply = %v, want an error wrapping ErrRefused", err)
			}

			if !maps.Equal(snapshot(t, dir), before) {
				t.Error("the refused Apply changed the store")
			}
		})
	}
}

func TestApplyDeleteFailureIsNoRefusal(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()
			blob := []byte("floating")
			p := c.blobPath(registrytest.Digest(blob))
			writeFile(t, dir, p, blob)

			inner := failingDeleteDriver{newDriver(t, dir)}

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
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
			f := pushFixture(t, baseUrl)

			stop()

			uploads := filepath.Join(dir, ".uploads")

			entries, err := os.ReadDir(filepath.Join(uploads, ubuntu))
			if err != nil || len(entries) != 0 {
				t.Fatalf("after the push: %v, %v, want an empty repository directory", entries, err)
			}

			stray := ".uploads/keep/notes.txt"
			writeFile(t, dir, stray, []byte("not an upload"))

			inner := newDriver(t, dir)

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

			repos := filepath.Join(uploads, "docker.io")
			if _, err := os.Stat(repos); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("upload directories after Apply: %v, want them gone", err)
			}

			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(stray))); err != nil {
				t.Errorf("stray file after Apply: %v, want it kept", err)
			}

			baseUrl, _ = startServer(t, dir, c.layout, true)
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
