package distproxy

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestOrasCopyWithOras copies a multi-platform image with nested referrers
// between stores and from and to a session on localhost that plays a real
// remote registry, through the real oras.
func TestOrasCopyWithOras(t *testing.T) {
	requireOras(t)

	t.Run("store to stores", func(t *testing.T) {
		srcStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "registry"}
		img := seedSkopeoImage(t, srcStore, testRepo, "multi")

		for _, layout := range []string{"registry", "modified-oci", "flat"} {
			dest := StoreConfig{Dir: filepath.Join(t.TempDir(), layout), Layout: layout}
			cfg := orasCopyTestConfig(srcStore, dest, "oras")

			// The second run meets a destination that holds everything, which
			// write-once accepts.
			for range 2 {
				stderr := runOrasCopy(t, cfg, OrasCopyRun{Refs: []string{testRepo + ":multi"}}, 0)
				if !strings.Contains(stderr, "oras cp: 1 of 1 images copied, 0 failed") {
					t.Errorf("%s: stderr:\n%s\nwant one image copied", layout, stderr)
				}
			}

			img.assertCopied(t, dest, testRepo)
			assertManifest(t, dest, testRepo, "multi", img.index)
		}
	})

	t.Run("by tag and digest", func(t *testing.T) {
		srcStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "registry"}
		img := seedSkopeoImage(t, srcStore, testRepo, "multi")
		dest := StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}

		// The options of the wrapper follow these contrary options and win.
		runOrasCopy(t, orasCopyTestConfig(srcStore, dest, "oras"), OrasCopyRun{
			Refs: []string{testRepo + ":v2@" + digest(img.index)},
			Options: []string{
				"--recursive=false", "--from-plain-http=false",
				"--to-distribution-spec", "v1.1-referrers-tag",
			},
		}, 0)

		img.assertCopied(t, dest, testRepo)
		assertManifest(t, dest, testRepo, "v2", img.index)
		assertNoReferrersTag(t, dest, testRepo)
	})

	t.Run("by digest only", func(t *testing.T) {
		srcStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "registry"}
		img := seedSkopeoImage(t, srcStore, testRepo, "multi")
		dest := StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}

		runOrasCopy(t, orasCopyTestConfig(srcStore, dest, "oras"), OrasCopyRun{
			Refs: []string{testRepo + "@" + digest(img.index)},
		}, 0)

		img.assertCopied(t, dest, testRepo)
	})

	t.Run("remote source", func(t *testing.T) {
		remoteStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "remote"), Layout: "registry"}
		img := seedSkopeoImage(t, remoteStore, "library/app", "v1")
		remote := startTestSession(t, storeOnly(remoteStore), SessionOption{ReadOnly: true})

		dest := StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}
		cfg := orasCopyTestConfig(StoreConfig{}, dest, "oras")
		cfg.Copy.SrcRemote = true

		runOrasCopy(t, cfg, OrasCopyRun{
			Refs:    []string{remote.Addr() + "/library/app:v1"},
			Options: []string{"--from-plain-http"},
		}, 0)

		img.assertCopied(t, dest, aliasRepo(t, remote.Addr(), "library/app"))
	})

	t.Run("remote destination", func(t *testing.T) {
		remoteStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "remote"), Layout: "registry"}
		remote := startTestSession(t, storeOnly(remoteStore), SessionOption{})

		srcStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "registry"}
		img := seedSkopeoImage(t, srcStore, aliasRepo(t, remote.Addr(), "library/app"), "v1")

		cfg := orasCopyTestConfig(srcStore, StoreConfig{}, "oras")
		cfg.Copy.DestRemote = true

		runOrasCopy(t, cfg, OrasCopyRun{
			Refs:    []string{remote.Addr() + "/library/app:v1"},
			Options: []string{"--to-plain-http"},
		}, 0)

		img.assertServed(t, remote.Handler(), "library/app")
	})

	t.Run("missing ref", func(t *testing.T) {
		srcStore := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "registry"}
		img := seedSkopeoImage(t, srcStore, testRepo, "multi")
		dest := StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}
		missing := "docker.io/library/none:v1"

		stderr := runOrasCopy(t, orasCopyTestConfig(srcStore, dest, "oras"), OrasCopyRun{
			Refs: []string{missing, testRepo + ":multi"},
		}, 1)

		if !strings.Contains(stderr, "oras cp: failed: "+missing+": oras exited with 1") ||
			!strings.Contains(stderr, "oras cp: 1 of 2 images copied, 1 failed") {
			t.Errorf("stderr:\n%s\nwant the failed ref and the count", stderr)
		}

		img.assertCopied(t, dest, testRepo)
	})
}
