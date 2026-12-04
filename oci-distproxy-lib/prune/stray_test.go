package prune_test

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestNewPlanKeepsReferrerWithoutDigestRef(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
			f := pushFixture(t, baseUrl)

			stop()

			switch c.layout {
			case exportlayout.ModifiedOci:
				ref := filepath.Join(dir, "refs", ubuntu, "_sha256", hexOf(f.sbom.ManifestDigest))
				if err := os.RemoveAll(ref); err != nil {
					t.Fatal(err)
				}
			case exportlayout.Flat:
				editRefSet(t, dir, func(set map[string]any) {
					delete(set["refs"].(map[string]any), ubuntu+"@"+f.sbom.ManifestDigest)
				})
			}

			assertPlan(t, dir, c.layout, prune.Plan{})
		})
	}
}

func TestNewPlanRefusesUnknownRefSetKey(t *testing.T) {
	dir := t.TempDir()

	baseUrl, stop := startServer(t, dir, exportlayout.Flat, true)
	pushFixture(t, baseUrl)
	stop()

	editRefSet(t, dir, func(set map[string]any) { set["future"] = map[string]any{} })

	assertRefused(t, dir, exportlayout.Flat, "future")
}

func TestNewPlanReadsRefFilesWithWhitespace(t *testing.T) {
	dir := t.TempDir()

	baseUrl, stop := startServer(t, dir, exportlayout.ModifiedOci, true)
	pushFixture(t, baseUrl)
	stop()

	for _, name := range []string{"oci-layout", "index.json"} {
		p := filepath.Join(dir, "refs", ubuntu, "_tag", "24.04", name)

		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}

		writeFile(t, dir, filepath.ToSlash(filepath.Join("refs", ubuntu, "_tag", "24.04", name)),
			append(append([]byte("\n  "), b...), "\n"...))
	}

	assertPlan(t, dir, exportlayout.ModifiedOci, prune.Plan{})
}

func TestApplyLeavesStrayFiles(t *testing.T) {
	for _, c := range layoutCases {
		t.Run(string(c.layout), func(t *testing.T) {
			dir := t.TempDir()

			baseUrl, stop := startServer(t, dir, c.layout, true)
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
				writeFile(t, dir, p, []byte("stray"))
			}

			assertPlan(t, dir, c.layout, prune.Plan{Blobs: []prune.Item{
				item(c.blobPath(registrytest.Digest(floating)), floating),
			}})

			plan, err := prune.NewPlan(t.Context(), newDriver(t, dir), c.layout)
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}

			if err := prune.Apply(t.Context(), newDriver(t, dir), plan); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			for _, p := range strays {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
					t.Errorf("stray %s after Apply: %v", p, err)
				}
			}
		})
	}
}

// editRefSet rewrites refset.json of the flat store in dir with edit.
func editRefSet(t *testing.T, dir string, edit func(set map[string]any)) {
	t.Helper()

	p := filepath.Join(dir, "refset.json")

	b, err := os.ReadFile(p)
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

	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
