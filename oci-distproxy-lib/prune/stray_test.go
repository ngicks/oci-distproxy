package prune_test

import (
	"encoding/json"
	"path"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestNewPlanKeepsReferrerWithoutDigestRef(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, true)
			f := pushFixture(t, baseUrl)

			stop()

			switch c.layout {
			case exportlayout.ModifiedOci:
				removeFile(t, st, "refs/"+ubuntu+"/_sha256/"+hexOf(f.sbom.ManifestDigest))
			case exportlayout.Flat:
				editRefSet(t, st, func(set map[string]any) {
					delete(set["refs"].(map[string]any), ubuntu+"@"+f.sbom.ManifestDigest)
				})
			}

			assertPlan(t, st, c.layout, prune.Plan{})
		})
	}
}

func TestNewPlanRefusesUnknownRefSetKey(t *testing.T) {
	st := newDirStore(t)

	baseUrl, stop := startServer(t, st, exportlayout.Flat, true)
	pushFixture(t, baseUrl)
	stop()

	editRefSet(t, st, func(set map[string]any) { set["future"] = map[string]any{} })

	assertRefused(t, st, exportlayout.Flat, "future")
}

func TestNewPlanReadsRefFilesWithWhitespace(t *testing.T) {
	st := newDirStore(t)

	baseUrl, stop := startServer(t, st, exportlayout.ModifiedOci, true)
	pushFixture(t, baseUrl)
	stop()

	for _, name := range []string{"oci-layout", "index.json"} {
		p := "/refs/" + ubuntu + "/_tag/24.04/" + name

		b, err := st.open(t).GetContent(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}

		writeFile(t, st, p, append(append([]byte("\n  "), b...), "\n"...))
	}

	assertPlan(t, st, exportlayout.ModifiedOci, prune.Plan{})
}

func TestApplyLeavesStrayFiles(t *testing.T) {
	for _, c := range storeCases {
		t.Run(c.name(), func(t *testing.T) {
			st := c.newStore(t)

			baseUrl, stop := startServer(t, st, c.layout, true)
			pushFixture(t, baseUrl)

			floating := []byte("floating")
			registrytest.PushBlob(t, baseUrl, ubuntu, floating)
			stop()

			blob := c.blobPath(registrytest.Digest(floating))
			pool := strings.TrimSuffix(path.Dir(blob), "/")
			hexName := path.Base(blob)
			strays := []string{
				pool + "/README",
				pool + "/README" + tempSuffix,
				pool + "/x.tmp",
				pool + "/" + hexName + ".ABCDEFGHIJKLMNOPQRSTUVWXY.tmp",
				pool + "/" + hexName + ".abcdefghijklmnopqrstuvwxyz.tmp",
				pool + "/has space",
				pool + "/sha256_zz",
			}

			if c.layout == exportlayout.ModifiedOci {
				refDir := "/refs/" + ubuntu + "/_tag/24.04"
				strays = append(strays,
					refDir+"/README",
					refDir+"/notes"+tempSuffix,
					"/refs/"+ubuntu+"/README",
					"/README"+tempSuffix,
				)
			}

			for _, p := range strays {
				writeFile(t, st, p, []byte("stray"))
			}

			assertPlan(t, st, c.layout, prune.Plan{Blobs: []prune.Item{
				item(c.blobPath(registrytest.Digest(floating)), floating),
			}})

			plan, err := prune.NewPlan(t.Context(), st.open(t), c.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			if err := prune.Apply(t.Context(), st.open(t), plan); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			files := snapshot(t, st)
			for _, p := range strays {
				if _, ok := files[strings.TrimPrefix(p, "/")]; !ok {
					t.Errorf("stray %s is gone after Apply", p)
				}
			}
		})
	}
}

// editRefSet rewrites refset.json of the flat store st with edit.
func editRefSet(t *testing.T, st store, edit func(set map[string]any)) {
	t.Helper()

	b, err := st.open(t).GetContent(t.Context(), "/refset.json")
	if err != nil {
		t.Fatal(err)
	}

	var set map[string]any
	if err := json.Unmarshal(b, &set); err != nil {
		t.Fatal(err)
	}

	edit(set)

	if b, err = json.Marshal(set); err != nil {
		t.Fatal(err)
	}

	writeFile(t, st, "refset.json", b)
}
