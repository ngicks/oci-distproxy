package prune_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestInterruptedFirstPush(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
			img := registrytest.NewImage(t, "first")
			registrytest.PushBlob(t, baseUrl, ubuntu, img.Config)
			registrytest.PushBlob(t, baseUrl, ubuntu, img.Layer)
			startUpload(t, baseUrl, ubuntu, []byte("partial"))
			stop()

			inner := newDriver(t, dir)

			plan, err := prune.NewPlan(t.Context(), inner, c.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			wantBlobs := sortedItems(
				item(c.blobPath(registrytest.Digest(img.Config)), img.Config),
				item(c.blobPath(registrytest.Digest(img.Layer)), img.Layer),
			)
			if !slices.Equal(plan.Blobs, wantBlobs) {
				t.Errorf("Blobs = %v, want %v", plan.Blobs, wantBlobs)
			}

			if len(plan.Uploads) == 0 {
				t.Error("Uploads is empty, want the files of the unfinished upload")
			}

			if len(plan.Temporary) != 0 {
				t.Errorf("Temporary = %v, want none", plan.Temporary)
			}

			if err := prune.Apply(t.Context(), inner, plan); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			for p := range snapshot(t, dir) {
				if !strings.HasSuffix(p, "/") {
					t.Errorf("file %s left after Apply, want no files", p)
				}
			}

			assertPlan(t, dir, c.layout, prune.Plan{})

			baseUrl, _ = startServer(t, dir, c.layout, true)
			f := pushFixture(t, baseUrl)
			assertServes(t, baseUrl, f)
		})
	}
}
