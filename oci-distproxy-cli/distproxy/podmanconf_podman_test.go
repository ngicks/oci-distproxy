package distproxy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/podmanconf"
)

// TestPodmanconfWithPodman runs the real podman with a generated
// registries.conf and the dead proxy, so every attempt to reach a real
// registry fails.
func TestPodmanconfWithPodman(t *testing.T) {
	requirePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()

	sess := startTestSession(t, cfg, SessionOption{})

	ref := testImageRef(t, "podmanconf")
	pushPodmanImage(t, "http://"+sess.Addr(), ref)

	text, err := podmanconf.Registries(sess.Addr(), []string{"docker.io", "localhost:5000"})
	if err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join(t.TempDir(), "registries.conf")
	if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	removePodmanImage(t, ref)

	out, _, err := runPodmanWithConf(t, conf, 2*time.Minute, "pull", "--quiet", ref)
	if err != nil {
		t.Fatalf("podman pull %s: %v\n%s", ref, err, out)
	}

	if !podmanImageExists(t, ref) {
		t.Errorf("podman image exists %s: no, want the original name", ref)
	}

	t.Run("blocked", func(t *testing.T) {
		// podman names the matching prefix in its refusal. ghcr.io is no
		// host of the store, so the wildcard *.io blocks it.
		for _, tc := range []struct{ ref, registry string }{
			{"ghcr.io/oci-distproxy-test/none:v1", "*.io"},
			{"10.0.0.1:5000/x:y", "*.1"},
		} {
			out, took, err := runPodmanWithConf(t, conf, time.Minute, "pull", tc.ref)
			if err == nil {
				t.Errorf("podman pull %s succeeded, want it blocked", tc.ref)
			}

			if want := "registry " + tc.registry + " is blocked"; !strings.Contains(out, want) {
				t.Errorf("podman pull %s: output\n%s\nwant %q", tc.ref, out, want)
			}

			// The block stops podman before any connection, and a retry
			// against the dead proxy would take seconds.
			if took > 10*time.Second {
				t.Errorf("podman pull %s took %s, want a refusal without network", tc.ref, took)
			}
		}
	})

	t.Run("host without a dot", func(t *testing.T) {
		// localhost:5000 is a host of the store without the image.
		// localhost:5001 is no host of the store, and no wildcard covers a
		// host without a dot, so podman tries it through the dead proxy.
		// Either pull must fail without a hang and without an image.
		for _, missing := range []string{"localhost:5000/x:y", "localhost:5001/x:y"} {
			removePodmanImage(t, missing)

			out, _, err := runPodmanWithConf(t, conf, time.Minute, "pull", "--retry", "0", missing)
			if err == nil {
				t.Errorf("podman pull %s succeeded:\n%s", missing, out)
			}

			if podmanImageExists(t, missing) {
				t.Errorf("podman image exists %s: yes, want no image", missing)
			}
		}
	})
}
