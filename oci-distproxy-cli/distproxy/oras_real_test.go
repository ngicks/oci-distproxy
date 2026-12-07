package distproxy

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOrasWithOras runs every single-store command with the real oras on
// each layout.
func TestOrasWithOras(t *testing.T) {
	requireOras(t)

	const (
		image = "docker.io/library/app:v1"
		notes = "registry.corp:5000/team/notes"
	)

	for _, layout := range []string{"registry", "modified-oci", "flat"} {
		t.Run(layout, func(t *testing.T) {
			store := StoreConfig{Dir: filepath.Join(t.TempDir(), "store"), Layout: layout}
			img := newMultiPlatform()

			sess := startTestSession(t, storeOnly(store), SessionOption{})
			img.seed(t, "http://"+sess.Addr(), "docker.io/library/app", "v1")

			if err := sess.Close(); err != nil {
				t.Fatal(err)
			}

			cfg := storeOnly(store)

			t.Chdir(t.TempDir())

			for name, content := range map[string]string{"sig.txt": "sig", "notes.txt": "notes"} {
				if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			runOras(t, cfg, []string{"attach"}, []string{image, "sig.txt"},
				"--artifact-type", "application/x-test")

			var tree orasDiscoverTree
			if err := json.Unmarshal(
				[]byte(runOras(t, cfg, []string{"discover"}, []string{image}, "--format", "json")),
				&tree,
			); err != nil {
				t.Fatal(err)
			}

			if tree.Digest != digest(img.index) || len(tree.Referrers) != 1 ||
				tree.Referrers[0].ArtifactType != "application/x-test" {
				t.Errorf(
					"discover = %+v, want the index with one application/x-test referrer",
					tree,
				)
			}

			runOras(t, cfg, []string{"push"}, []string{notes + ":v1,v2", "notes.txt"})
			runOras(t, cfg, []string{"tag"}, []string{notes + ":v2", "v3"})

			pushed := strings.TrimSpace(
				runOras(t, cfg, []string{"resolve"}, []string{notes + ":v3"}),
			)
			runOras(t, cfg, []string{"manifest", "fetch"}, []string{notes + "@" + pushed},
				"--output", "m.json")
			runOras(t, cfg, []string{"manifest", "push"}, []string{notes + ":v4", "m.json"})

			if got := strings.TrimSpace(
				runOras(t, cfg, []string{"resolve"}, []string{notes + ":v4"}),
			); got != pushed {
				t.Errorf("v4 resolves to %s, want %s", got, pushed)
			}

			runOras(t, cfg, []string{"pull"}, []string{notes + ":v4"}, "-o", "out")

			if b, err := os.ReadFile(filepath.Join("out", "notes.txt")); err != nil ||
				string(b) != "notes" {
				t.Errorf("pulled notes.txt = %q, %v; want notes", b, err)
			}
		})
	}
}

// orasDiscoverTree is the part of the json output of oras discover that the
// tests read.
type orasDiscoverTree struct {
	Digest    string               `json:"digest"`
	Referrers []orasDiscoverDetail `json:"referrers"`
}

// orasDiscoverDetail is one referrer in orasDiscoverTree.
type orasDiscoverDetail struct {
	Digest       string               `json:"digest"`
	ArtifactType string               `json:"artifactType"`
	Referrers    []orasDiscoverDetail `json:"referrers"`
}

// runOras runs OrasRunCommand and fails unless oras exits 0. It returns the
// stdout of oras.
func runOras(t *testing.T, cfg Config, command, args []string, options ...string) string {
	t.Helper()

	var stdout bytes.Buffer

	stderr := &lockedBuffer{}

	code, err := OrasRunCommand(t.Context(), cfg, OrasRun{
		Command: command, Args: args, Options: options, Stdout: &stdout, Stderr: stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("oras %s %q %q = %d, %v; stderr:\n%s", strings.Join(command, " "), args,
			options, code, err, stderr)
	}

	return stdout.String()
}

// requireOras skips the test under -short and when oras is not on PATH. It
// gives oras an empty home and no credential file or cache of the user, and
// the dead proxy of deadProxyEnv, so a request that leaves the machine
// fails.
func requireOras(t *testing.T) {
	t.Helper()

	if testing.Short() {
		t.Skip("runs the real oras")
	}

	if _, err := exec.LookPath("oras"); err != nil {
		t.Skip("oras is not on PATH")
	}

	t.Setenv("HOME", t.TempDir())

	for _, name := range []string{"DOCKER_CONFIG", "ORAS_CACHE"} {
		// Setenv restores the variable after the test; Unsetenv removes it
		// for the test.
		t.Setenv(name, "")

		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}

	for _, kv := range deadProxyEnv {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
}
