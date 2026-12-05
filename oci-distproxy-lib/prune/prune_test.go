package prune_test

import (
	"bytes"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestNewPlanCleanStore(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, true)
			pushFixture(t, baseUrl)
			stop()

			assertPlan(t, st, c.layout, prune.Plan{})
		})
	}
}

func TestNewPlanEmptyStore(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			assertPlan(t, c.newStore(t), c.layout, prune.Plan{})
		})
	}
}

func TestNewPlanInterruptedPush(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, true)
			f := pushFixture(t, baseUrl)

			// The third image shares its layer with the fixture, so only its
			// config is new.
			third := registrytest.NewPlatformImage(t, "base", "riscv64")
			other := registrytest.NewImage(t, "interrupted")

			for _, b := range [][]byte{third.Config, third.Layer, other.Config, other.Layer} {
				registrytest.PushBlob(t, baseUrl, ubuntu, b)
			}

			stop()

			if !bytes.Equal(third.Layer, f.solo.Layer) {
				t.Fatal("the third image does not share the layer of the fixture")
			}

			assertPlan(t, st, c.layout, prune.Plan{Blobs: sortedItems(
				item(c.blobPath(registrytest.Digest(third.Config)), third.Config),
				item(c.blobPath(registrytest.Digest(other.Config)), other.Config),
				item(c.blobPath(registrytest.Digest(other.Layer)), other.Layer),
			)})
		})
	}
}

func TestNewPlanAfterDelete(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, false)
			pushFixture(t, baseUrl)

			gone := registrytest.NewPlatformImage(t, "deleted", "amd64")
			kept := registrytest.NewPlatformImage(t, "deleted", "arm64")
			registrytest.Push(t, baseUrl, app, "gone", gone)
			registrytest.Push(t, baseUrl, app, "kept", kept)

			for _, reference := range []string{"gone", gone.ManifestDigest} {
				resp, body := registrytest.DeleteManifest(t, baseUrl, app, reference)
				if resp.StatusCode != http.StatusAccepted {
					t.Fatalf("DELETE %s: status %d, body %s", reference, resp.StatusCode, body)
				}
			}

			stop()

			assertPlan(t, st, c.layout, prune.Plan{Blobs: sortedItems(
				item(c.blobPath(gone.ManifestDigest), gone.Manifest),
				item(c.blobPath(registrytest.Digest(gone.Config)), gone.Config),
			)})
		})
	}
}

func TestApply(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, true)
			f := pushFixture(t, baseUrl)

			floating := registrytest.NewImage(t, "floating")
			registrytest.PushBlob(t, baseUrl, ubuntu, floating.Config)
			startUpload(t, baseUrl, ubuntu, []byte("partial"))
			stop()

			planted := []byte("planted")
			writeFile(t, st, ".uploads/x/y/data", planted)

			poolTemp := c.blobPath(f.solo.ManifestDigest) + tempSuffix
			writeFile(t, st, poolTemp, planted)

			want := []prune.Item{item(poolTemp, planted)}

			switch c.layout {
			case exportlayout.Flat:
				p := "/refset.json" + tempSuffix
				writeFile(t, st, p, planted)
				want = append(want, item(p, planted))
			case exportlayout.ModifiedOci:
				p := "/refs/" + ubuntu + "/_tag/24.04/index.json" + tempSuffix
				writeFile(t, st, p, planted)

				layout := []byte(`{"imageLayoutVersion":"1.0.0"}`)
				uncommitted := "/refs/" + ubuntu + "/_tag/uncommitted/oci-layout"
				writeFile(t, st, uncommitted, layout)

				want = append(want, item(p, planted), item(uncommitted, layout))
			}

			inner := st.open(t)

			plan, err := prune.NewPlan(t.Context(), inner, c.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			wantBlobs := []prune.Item{
				item(c.blobPath(registrytest.Digest(floating.Config)), floating.Config),
			}
			if !reflect.DeepEqual(plan.Blobs, wantBlobs) {
				t.Errorf("Blobs = %v, want %v", plan.Blobs, wantBlobs)
			}

			if want = sortedItems(want...); !reflect.DeepEqual(plan.Temporary, want) {
				t.Errorf("Temporary = %v, want %v", plan.Temporary, want)
			}

			assertUploads(t, st, plan.Uploads, planted)

			if err := prune.Apply(t.Context(), inner, plan); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			for _, it := range slices.Concat(plan.Blobs, plan.Uploads, plan.Temporary) {
				if exists(t, st, it.Path) {
					t.Errorf("%s exists after Apply, want it gone", it.Path)
				}
			}

			if exists(t, st, ".uploads") {
				t.Error(".uploads exists after Apply, want it gone")
			}

			if c.layout == exportlayout.ModifiedOci {
				if p := "refs/" + ubuntu + "/_tag/uncommitted"; exists(t, st, p) {
					t.Errorf("uncommitted ref directory %s exists after Apply", p)
				}
			}

			assertPlan(t, st, c.layout, prune.Plan{})

			baseUrl, _ = startServer(t, st, c.layout, true)
			assertServes(t, baseUrl, f)
		})
	}
}

// assertUploads checks that uploads holds the planted file and the files of
// the unfinished upload.
//
// In a bucket the data of an unfinished upload is a multipart upload, which
// no listing shows until it completes. The plan then holds the other files
// of the upload, and the multipart upload stays in the bucket until a
// lifecycle rule of the bucket aborts it.
func assertUploads(t *testing.T, st store, uploads []prune.Item, planted []byte) {
	t.Helper()

	var foundPlanted, foundData bool

	for _, it := range uploads {
		inUpload := strings.HasPrefix(it.Path, "/.uploads/"+ubuntu+"/")

		switch {
		case it == item("/.uploads/x/y/data", planted):
			foundPlanted = true
		case inUpload && st.dir != "" && strings.HasSuffix(it.Path, "/data") &&
			it.Size == int64(len("partial")):
			foundData = true
		case inUpload && st.dir == "" && strings.HasSuffix(it.Path, "/startedat"):
			foundData = true
		case !strings.HasPrefix(it.Path, "/.uploads/"):
			t.Errorf("upload item %s is outside .uploads", it.Path)
		}
	}

	if !foundPlanted || !foundData {
		t.Errorf("Uploads = %v, want the planted file and the unfinished upload", uploads)
	}
}

func TestNewPlanSubsetStore(t *testing.T) {
	for _, c := range storeCases {
		for _, keepRef := range []bool{true, false} {
			name := string(c.layout) + "/without digest ref"
			if keepRef {
				name = string(c.layout) + "/with digest ref"
			}

			t.Run(name, func(t *testing.T) {
				st := c.newStore(t)

				baseUrl, stop := startServer(t, st, c.layout, false)
				f := pushFixture(t, baseUrl)
				absent := f.index.Images[1]

				if !keepRef {
					resp, body := registrytest.DeleteManifest(
						t,
						baseUrl,
						ubuntu,
						absent.ManifestDigest,
					)
					if resp.StatusCode != http.StatusAccepted {
						t.Fatalf("DELETE platform: status %d, body %s", resp.StatusCode, body)
					}
				}

				stop()

				removeFile(t, st, c.blobPath(absent.ManifestDigest))

				// Only the manifest of the absent platform reached its config.
				assertPlan(t, st, c.layout, prune.Plan{Blobs: []prune.Item{
					item(c.blobPath(registrytest.Digest(absent.Config)), absent.Config),
				}})
			})
		}
	}
}

func assertPlan(t *testing.T, st store, layout exportlayout.Layout, want prune.Plan) {
	t.Helper()

	got, err := prune.NewPlan(t.Context(), st.open(t), layout)
	if err != nil {
		t.Fatalf("NewPlan: %v", err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("NewPlan = %+v, want %+v", got, want)
	}
}
