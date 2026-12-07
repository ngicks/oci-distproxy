package distproxy

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// TestGpgWithSkopeo signs and verifies images through the real skopeo with
// throwaway keys of a private GnuPG home.
func TestGpgWithSkopeo(t *testing.T) {
	requireGpg(t)

	key := gpgGenerateKey(t, "test <test@example.invalid>", "")
	other := gpgGenerateKey(t, "other <other@example.invalid>", "")
	keysMade := time.Now()
	keyFile := gpgExport(t, key)
	otherFile := gpgExport(t, other)

	store, img := gpgStore(t)
	ref := testRepo + ":multi"

	// An unsigned image and the signed index under another tag.
	sess := startTestSession(t, storeOnly(store), SessionOption{})
	baseUrl := "http://" + sess.Addr()

	if resp, body := pushImage(t, baseUrl, "docker.io/library/debian", "v1"); resp.StatusCode !=
		http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	putRepoManifest(t, baseUrl, testRepo, "other", ocispec.MediaTypeImageIndex, img.index)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := storeOnly(store)
	cfg.Gpg.Sign.Key = key

	waitUntilOld(t, keysMade)

	report := runGpgTest(t, GpgSign, cfg, []string{ref, gpgPortRef}, 0)
	signed := time.Now()

	for _, want := range []string{
		"signed " + ref + ": 3 manifests signed, 0 already signed",
		"signed " + gpgPortRef + ": 3 manifests signed, 0 already signed",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report:\n%s\nwant %q", report, want)
		}
	}

	// Every subtest checks the signatures, and a repeated sign checks the
	// present signatures before it signs.
	waitUntilOld(t, signed)

	t.Run("second sign adds nothing", func(t *testing.T) {
		report := runGpgTest(t, GpgSign, cfg, []string{ref}, 0)
		if !strings.Contains(report, "signed "+ref+": 0 manifests signed, 3 already signed") {
			t.Errorf("report:\n%s\nwant 3 already signed", report)
		}

		for _, m := range img.manifests() {
			if n := len(gpgSignatures(t, store, testRepo, m)); n != 1 {
				t.Errorf("manifest %s has %d signatures, want 1", digest(m), n)
			}
		}
	})

	verify := func(t *testing.T, gpg GpgVerifyConfig, refs []string, wantCode int) string {
		t.Helper()

		c := storeOnly(store)
		c.Gpg.Verify = gpg

		return runGpgTest(t, GpgVerify, c, refs, wantCode)
	}

	t.Run("key file", func(t *testing.T) {
		report := verify(t, GpgVerifyConfig{KeyFile: keyFile}, []string{ref, gpgPortRef}, 0)
		if !strings.Contains(report, "verified "+ref+": 3 manifests") ||
			!strings.Contains(report, "verified "+gpgPortRef+": 3 manifests") {
			t.Errorf("report:\n%s\nwant both refs verified", report)
		}
	})

	t.Run("fingerprint against the keyring", func(t *testing.T) {
		verify(t, GpgVerifyConfig{Fingerprints: []string{strings.ToLower(key)}}, []string{ref}, 0)
	})

	t.Run("key file narrowed", func(t *testing.T) {
		verify(t, GpgVerifyConfig{KeyFile: keyFile, Fingerprints: []string{key}}, []string{ref}, 0)
	})

	// Each want names the reason of the case, so a rejection of a key or a
	// signature from the future cannot pass for it.
	notAccepted := "verifying signature: signature by key " + key + " of " + key + " is not accepted"

	for _, tc := range []struct {
		name string
		gpg  GpgVerifyConfig
		ref  string
		want string
	}{
		{
			"unsigned image", GpgVerifyConfig{KeyFile: keyFile}, "docker.io/library/debian:v1",
			"no signature",
		},
		{
			"another tag", GpgVerifyConfig{KeyFile: keyFile}, testRepo + ":other",
			`Docker reference "` + ref + `" does not match "` + testRepo + `:other"`,
		},
		{
			// gpgme reports error 9, GPG_ERR_NO_PUBKEY, for a key the key
			// file lacks.
			"key file of another key", GpgVerifyConfig{KeyFile: otherFile}, ref,
			"verifying signature: Invalid GPG signature: gpgme.Signature{Summary:128, Fingerprint:\"" +
				key + "\", Status:gpgme.Error{err:0x9}",
		},
		{"another fingerprint", GpgVerifyConfig{Fingerprints: []string{other}}, ref, notAccepted},
		{
			"key file narrowed to another key",
			GpgVerifyConfig{KeyFile: keyFile, Fingerprints: []string{other}}, ref, notAccepted,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := verify(t, tc.gpg, []string{tc.ref}, 1)
			if !strings.Contains(report, "failed "+tc.ref+":\n  sha256:") ||
				!strings.Contains(report, tc.want) {
				t.Errorf("report:\n%s\nwant %s failed with %q", report, tc.ref, tc.want)
			}
		})
	}

	t.Run("alias form of a host with a port", func(t *testing.T) {
		c := storeOnly(store)
		c.Gpg.Verify = GpgVerifyConfig{KeyFile: keyFile}

		code, err := GpgVerify(t.Context(), c, GpgRun{Refs: []string{gpgPortRepo + ":v1"}})
		if err == nil || code != 0 || !strings.Contains(err.Error(), "has no registry host") {
			t.Errorf("GpgVerify = %d, %v; want the refusal of the alias", code, err)
		}
	})

	t.Run("digest ref", func(t *testing.T) {
		byDigest := testRepo + "@" + digest(img.platform)

		// A signature for the tag does not name the digest ref.
		report := verify(t, GpgVerifyConfig{KeyFile: keyFile}, []string{byDigest}, 1)

		want := `Docker reference "` + ref + `" does not match "` + byDigest + `"`
		if !strings.Contains(report, want) {
			t.Errorf("report:\n%s\nwant %q", report, want)
		}

		runGpgTest(t, GpgSign, cfg, []string{byDigest}, 0)
		waitUntilOld(t, time.Now())
		verify(t, GpgVerifyConfig{KeyFile: keyFile}, []string{byDigest, ref}, 0)
	})

	t.Run("after skopeo copy into a flat store", func(t *testing.T) {
		flat := StoreConfig{Dir: filepath.Join(t.TempDir(), "flat"), Layout: "flat"}
		runSkopeoCopy(t, skopeoTestConfig(store, flat), SkopeoCopyRun{Refs: []string{ref}}, 0)

		c := storeOnly(flat)
		c.Gpg.Verify = GpgVerifyConfig{KeyFile: keyFile}

		runGpgTest(t, GpgVerify, c, []string{ref}, 0)
	})

	t.Run("read-only store refused", func(t *testing.T) {
		c := cfg
		c.Serve.ReadOnly = true

		code, err := GpgSign(t.Context(), c, GpgRun{Refs: []string{ref}})
		if err == nil || code != 0 || !strings.Contains(err.Error(), "serve.read_only") {
			t.Errorf("GpgSign = %d, %v; want a refusal", code, err)
		}

		c = cfg
		c.Store = StoreConfig{Tar: filepath.Join(t.TempDir(), "x.tar"), Layout: "flat"}

		code, err = GpgSign(t.Context(), c, GpgRun{Refs: []string{ref}})
		if err == nil || code != 0 || !strings.Contains(err.Error(), "is read-only") {
			t.Errorf("GpgSign = %d, %v; want a refusal", code, err)
		}
	})
}

// TestGpgPassphraseWithSkopeo signs with a key that has a passphrase.
// Without a terminal, only the passphrase file supplies it.
func TestGpgPassphraseWithSkopeo(t *testing.T) {
	requireGpg(t)

	key := gpgGenerateKey(t, "pass <pass@example.invalid>", "correct horse")
	keyMade := time.Now()
	keyFile := gpgExport(t, key)

	pass := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(pass, []byte("correct horse"), 0o600); err != nil {
		t.Fatal(err)
	}

	store, img := gpgStore(t)
	ref := testRepo + ":multi"

	cfg := storeOnly(store)
	cfg.Gpg = GpgConfig{Sign: GpgSignConfig{Key: key}}

	// A key from the future would fail the sign below for that reason in
	// place of the missing passphrase.
	waitUntilOld(t, keyMade)

	t.Run("no passphrase and no terminal", func(t *testing.T) {
		// Neither a terminal nor a graphical pinentry may supply the
		// passphrase. The agent of requireGpg has no passphrase cached.
		for _, name := range []string{"DISPLAY", "WAYLAND_DISPLAY", "GPG_TTY"} {
			t.Setenv(name, "")
		}

		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		stderr := &lockedBuffer{}

		code, err := GpgSign(ctx, cfg, GpgRun{Refs: []string{ref}, Stderr: stderr})
		if err != nil || code != 1 {
			t.Fatalf("GpgSign = %d, %v; want 1; report:\n%s", code, err, stderr)
		}

		// The reason after the prefix of skopeo depends on the pinentry
		// installed, such as "No pinentry". gpg names a key from the future
		// "Unusable secret key", which is no missing passphrase.
		want := "failed " + ref + ": " + digest(img.index) + ": creating signature: "
		if !strings.Contains(stderr.String(), want) ||
			strings.Contains(stderr.String(), "Unusable secret key") {
			t.Errorf("report:\n%s\nwant %q for a missing passphrase", stderr, want)
		}

		if n := len(gpgSignatures(t, store, testRepo, img.index)); n != 0 {
			t.Errorf("index has %d signatures, want none", n)
		}
	})

	cfg.Gpg.Sign.PassphraseFile = pass

	runGpgTest(t, GpgSign, cfg, []string{ref}, 0)
	waitUntilOld(t, time.Now())

	cfg.Gpg = GpgConfig{Verify: GpgVerifyConfig{KeyFile: keyFile}}
	runGpgTest(t, GpgVerify, cfg, []string{ref}, 0)
}

// gpgMinAge is the age a throwaway key or a signature of a test reaches
// before anything uses or checks it. The system clock may step back by a
// second or two, as under WSL or after an NTP correction, and gpg rejects a
// key or a signature from the future. A test then fails with "signature
// expired", "Unusable secret key" or "Invalid GPG signature", or a negative
// test passes for that reason in place of its own.
const gpgMinAge = 5 * time.Second

// waitUntilOld blocks until gpgMinAge has passed since created. created is
// a time.Now of this process taken after the key or the signature came to
// exist, so time.Since measures on the monotonic clock, which a step of the
// system clock does not move.
func waitUntilOld(t *testing.T, created time.Time) {
	t.Helper()

	wait := gpgMinAge - time.Since(created)
	if wait <= 0 {
		return
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-timer.C:
	case <-t.Context().Done():
		t.Fatalf("waiting for a key or a signature to age: %v", t.Context().Err())
	}
}

// requireGpg skips the test under -short and when skopeo, gpg or gpgconf is
// not on PATH, and gives the test a private GnuPG home.
func requireGpg(t *testing.T) {
	t.Helper()

	requireSkopeo(t)

	for _, bin := range []string{"gpg", "gpgconf"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH", bin)
		}
	}

	// The socket of the gpg agent lives in the home, and a socket path is
	// limited to about 100 bytes, which a t.TempDir path may exceed.
	home, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GNUPGHOME", home)

	t.Cleanup(func() {
		cmd := exec.Command("gpgconf", "--kill", "all")

		cmd.Env = append(os.Environ(), "GNUPGHOME="+home)
		_ = cmd.Run()

		_ = os.RemoveAll(home)
	})
}

// gpgGenerateKey generates a signing key for uid in the GnuPG home of
// requireGpg and returns its fingerprint. An empty passphrase leaves the key
// unprotected.
//
// gpg self-signs the new key right after it creates it. A step back of the
// system clock between both makes the self-signature older than the key, and
// gpg fails with "Time conflict". The generation then waits gpgMinAge and
// tries again. A failed attempt leaves a key of uid behind, and without
// --yes gpg refuses a second key of the same uid. The fingerprint comes from
// the status line of the attempt that succeeded, so the key left behind does
// not count.
func gpgGenerateKey(t *testing.T, uid, passphrase string) string {
	t.Helper()

	args := []string{
		"--batch", "--yes", "--status-fd", "1",
		"--pinentry-mode", "loopback", "--passphrase", passphrase,
		"--quick-generate-key", uid, "ed25519", "sign", "never",
	}

	var status string

	for attempt := 1; ; attempt++ {
		stdout, stderr, err := gpgTry(args...)
		if err == nil {
			status = stdout
			break
		}

		if attempt == 3 || !strings.Contains(stderr, "Time conflict") {
			t.Fatalf("gpg %q: %v: %s", args, err, stderr)
		}

		t.Logf("gpg --quick-generate-key, attempt %d: %s", attempt, stderr)
		time.Sleep(gpgMinAge)
	}

	// The agent caches the passphrase of the new key. Only --passphrase-file
	// may supply it to skopeo.
	if out, err := exec.Command("gpgconf", "--kill", "gpg-agent").CombinedOutput(); err != nil {
		t.Fatalf("gpgconf --kill gpg-agent: %v: %s", err, out)
	}

	// KEY_CREATED <type> <fingerprint>
	for line := range strings.Lines(status) {
		if fields := strings.Fields(line); len(fields) >= 4 && fields[1] == "KEY_CREATED" {
			return fields[3]
		}
	}

	t.Fatalf("no KEY_CREATED status line for %s:\n%s", uid, status)

	return ""
}

// gpgExport writes the public key fpr to a new file and returns its path.
func gpgExport(t *testing.T, fpr string) string {
	t.Helper()

	name := filepath.Join(t.TempDir(), fpr+".gpg")
	if err := os.WriteFile(name, []byte(gpgRun(t, "--export", fpr)), 0o600); err != nil {
		t.Fatal(err)
	}

	return name
}

func gpgRun(t *testing.T, args ...string) string {
	t.Helper()

	stdout, stderr, err := gpgTry(args...)
	if err != nil {
		t.Fatalf("gpg %q: %v: %s", args, err, stderr)
	}

	return stdout
}

func gpgTry(args ...string) (stdout, stderr string, err error) {
	var outBuf, errBuf bytes.Buffer

	cmd := exec.Command("gpg", args...)
	cmd.Stdout, cmd.Stderr = &outBuf, &errBuf

	err = cmd.Run()

	return outBuf.String(), errBuf.String(), err
}
