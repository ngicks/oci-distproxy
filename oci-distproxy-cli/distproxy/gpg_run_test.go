package distproxy

import (
	"context"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestGpgNoListener(t *testing.T) {
	bin, _ := fakeSkopeo(t)
	store, _ := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}

	s, err := newGpgSigner(cfg)
	if err != nil {
		t.Fatal(err)
	}

	v, err := newGpgVerifier(cfg)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		command  string
		readOnly bool
		w        gpgWorker
	}{
		{gpgSignCommand, false, s},
		{gpgVerifyCommand, true, v},
	} {
		var addrs []string

		plan := gpgPlan{started: func(sess *Session) { addrs = append(addrs, sess.Addr()) }}

		code, err := runGpg(t.Context(), cfg, GpgRun{Refs: []string{gpgPortRef}}, tc.command,
			tc.readOnly, tc.w, plan)
		if err != nil || code != 0 {
			t.Fatalf("%s = %d, %v", tc.command, code, err)
		}

		if !slices.Equal(addrs, []string{""}) {
			t.Errorf("%s: session addresses = %q, want one session without a listener",
				tc.command, addrs)
		}
	}
}

func TestGpgNestedIndex(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":nested"

	// The outer index lists the index of img and, a second time, its amd64
	// manifest.
	outer := gpgPushIndex(t, store, testRepo, "nested", img.index, testManifest())

	report := runGpgTest(t, GpgSign, cfg, []string{ref}, 0)
	if !strings.Contains(report, "signed "+ref+": 4 manifests signed, 0 already signed") {
		t.Errorf("report:\n%s\nwant 4 manifests signed", report)
	}

	var signed []string

	for _, argv := range fakeArgvs(t, out) {
		if argv[0] == "standalone-sign" {
			signed = append(signed, filepath.Base(argv[1]))
		}
	}

	want := []string{
		manifestFile(outer), manifestFile(img.index), manifestFile(testManifest()),
		manifestFile(img.platform),
	}
	if !slices.Equal(signed, want) {
		t.Errorf("signed manifest files = %q, want %q", signed, want)
	}

	cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}

	report = runGpgTest(t, GpgVerify, cfg, []string{ref}, 0)
	if !strings.Contains(report, "verified "+ref+": 4 manifests\n") {
		t.Errorf("report:\n%s\nwant 4 manifests verified", report)
	}
}

func TestGpgNestedIndexUnsignedGrandchild(t *testing.T) {
	bin, _ := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":nested"
	platform := ocidigest.Digest(digest(img.platform))

	gpgPushIndex(t, store, testRepo, "nested", img.index)

	// The fake fails the sign of the arm64 manifest, which only the inner
	// index lists.
	t.Setenv("FAKE_SKOPEO_FAIL", platform.Encoded())
	runGpgTest(t, GpgSign, cfg, []string{ref}, 1)
	t.Setenv("FAKE_SKOPEO_FAIL", "")

	cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}

	report := runGpgTest(t, GpgVerify, cfg, []string{ref}, 1)

	want := "failed " + ref + ":\n  " + platform.String() + ": no signature\n"
	if !strings.Contains(report, want) || strings.Count(report, "\n  ") != 1 {
		t.Errorf("report:\n%s\nwant only %q", report, want)
	}
}

func TestGpgVerifyBrokenSignatureBesideAccepted(t *testing.T) {
	bin, _ := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":multi"

	runGpgTest(t, GpgSign, cfg, []string{ref}, 0)

	broken := gpgPushBrokenSignature(t, store, testRepo, img.index)

	cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}

	report := runGpgTest(t, GpgVerify, cfg, []string{ref}, 1)

	want := "failed " + ref + ":\n  " + digest(img.index) + ": signature " +
		digest(broken) + ": want one layer"
	if !strings.Contains(report, want) || strings.Count(report, "\n  ") != 1 {
		t.Errorf("report:\n%s\nwant only %q", report, want)
	}
}

func TestGpgSignBesideRejectedSignatures(t *testing.T) {
	for _, tc := range []struct {
		name string
		push func(t *testing.T, store StoreConfig, subject []byte)
	}{
		{
			// A signature that names the ref and the key but is not the
			// signature of the key, which the fake verify rejects.
			name: "forged",
			push: func(t *testing.T, store StoreConfig, subject []byte) {
				t.Helper()

				gpgPushSignature(t, store, testRepo, subject, []byte("forged"))
			},
		},
		{
			name: "unreadable",
			push: func(t *testing.T, store StoreConfig, subject []byte) {
				t.Helper()

				gpgPushBrokenSignature(t, store, testRepo, subject)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, out := fakeSkopeo(t)
			store, img := gpgStore(t)
			cfg := gpgTestConfig(store, bin)
			ref := testRepo + ":multi"

			tc.push(t, store, img.index)

			report := runGpgTest(t, GpgSign, cfg, []string{ref}, 0)
			if !strings.Contains(report, "signed "+ref+": 3 manifests signed, 0 already signed") {
				t.Errorf("report:\n%s\nwant 3 manifests signed", report)
			}

			if n := len(gpgSignatures(t, store, testRepo, img.index)); n != 2 {
				t.Errorf("index has %d signature artifacts, want 2", n)
			}

			verifies := 0

			for _, argv := range fakeArgvs(t, out) {
				if argv[0] == "standalone-verify" {
					verifies++
				}
			}

			wantVerifies := map[string]int{"forged": 1, "unreadable": 0}[tc.name]
			if verifies != wantVerifies {
				t.Errorf("standalone-verify ran %d times, want %d", verifies, wantVerifies)
			}

			// A rejected signature beside an accepted one passes, and an
			// unreadable one fails the manifest.
			cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}
			runGpgTest(t, GpgVerify, cfg, []string{ref},
				map[string]int{"forged": 0, "unreadable": 1}[tc.name])
		})
	}
}

// TestGpgSignCancel ends ctx while the first of two refs signs, and checks
// that skopeo gets SIGTERM after the grace and that the second ref does not
// start.
func TestGpgSignCancel(t *testing.T) {
	bin, out := fakeSkopeo(t)
	t.Setenv("FAKE_SKOPEO_SLEEP", "30")

	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)

	s, err := newGpgSigner(cfg)
	if err != nil {
		t.Fatal(err)
	}

	stderr := &lockedBuffer{}
	start := time.Now()

	code, err := runGpg(
		cancelWhenStarted(t, out), cfg,
		GpgRun{Refs: []string{testRepo + ":multi", gpgPortRef}, Stderr: stderr},
		gpgSignCommand, false, s,
		gpgPlan{skopeo: skopeoPlan{termGrace: 50 * time.Millisecond, killGrace: time.Second}},
	)

	if !errors.Is(err, context.Canceled) || code != 0 {
		t.Errorf("runGpg = %d, %v; want context.Canceled", code, err)
	}

	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("runGpg took %s, want the end after the grace", took)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("skopeo ran %d times, want 1", n)
	}

	for _, want := range []string{
		"failed " + testRepo + ":multi: " + digest(img.index) + ": skopeo exited with 143",
		"gpg sign: 0 of 2 refs signed, 1 failed, 1 not started",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}
}

// TestGpgSignCancelInSkipCheck ends ctx while the skip check verifies the
// signature that a manifest has, and checks that no sign starts after it.
func TestGpgSignCancelInSkipCheck(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":multi"

	runGpgTest(t, GpgSign, cfg, []string{ref}, 0)

	calls := fakeCalls(t, out)

	t.Setenv("FAKE_SKOPEO_SLEEP", "30")

	s, err := newGpgSigner(cfg)
	if err != nil {
		t.Fatal(err)
	}

	stderr := &lockedBuffer{}

	code, err := runGpg(
		cancelWhenStarted(t, out), cfg, GpgRun{Refs: []string{ref}, Stderr: stderr},
		gpgSignCommand, false, s,
		gpgPlan{skopeo: skopeoPlan{termGrace: 50 * time.Millisecond, killGrace: time.Second}},
	)
	if !errors.Is(err, context.Canceled) || code != 0 {
		t.Errorf("runGpg = %d, %v; want context.Canceled", code, err)
	}

	if argvs := fakeArgvs(t, out)[calls:]; len(argvs) != 1 || argvs[0][0] != "standalone-verify" {
		t.Errorf("skopeo calls after the cancel = %q, want one standalone-verify", argvs)
	}

	want := "failed " + ref + ": " + digest(img.index) + ": interrupted"
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr:\n%s\nwant %q", stderr, want)
	}
}

// gpgPushIndex stores an OCI index of the manifests children in repo of
// store under tag and returns it.
func gpgPushIndex(t *testing.T, store StoreConfig, repo, tag string, children ...[]byte) []byte {
	t.Helper()

	index := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex}

	for _, c := range children {
		var probe struct {
			MediaType string `json:"mediaType"`
		}

		if err := json.Unmarshal(c, &probe); err != nil {
			t.Fatal(err)
		}

		index.Manifests = append(index.Manifests, ocispec.Descriptor{
			MediaType: probe.MediaType,
			Digest:    ocidigest.Digest(digest(c)),
			Size:      int64(len(c)),
		})
	}

	body, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	putRepoManifest(t, "http://"+sess.Addr(), repo, tag, ocispec.MediaTypeImageIndex, body)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return body
}

// gpgPushSignature stores sig as a signature artifact of the index subject
// for testRepo:multi and gpgTestKey, and returns the artifact.
func gpgPushSignature(t *testing.T, store StoreConfig, repo string, subject, sig []byte) []byte {
	t.Helper()

	artifact, err := signatureArtifact(gpgIndexDescriptor(subject), sig, testRepo+":multi",
		gpgTestKey)
	if err != nil {
		t.Fatal(err)
	}

	gpgPushArtifact(t, store, repo, artifact, sig)

	return artifact
}

// gpgPushBrokenSignature stores a signature artifact of the index subject
// whose layer has another media type, and returns the artifact.
func gpgPushBrokenSignature(t *testing.T, store StoreConfig, repo string, subject []byte) []byte {
	t.Helper()

	blob := []byte("not a signature")
	desc := gpgIndexDescriptor(subject)

	artifact, err := json.Marshal(ocispec.Manifest{
		SchemaVersion: 2,
		MediaType:     ocispec.MediaTypeImageManifest,
		ArtifactType:  SignatureArtifactType,
		Config:        ocispec.DescriptorEmptyJSON,
		Layers: []ocispec.Descriptor{{
			MediaType: "application/octet-stream",
			Digest:    ocidigest.FromBytes(blob),
			Size:      int64(len(blob)),
		}},
		Subject: &desc,
	})
	if err != nil {
		t.Fatal(err)
	}

	gpgPushArtifact(t, store, repo, artifact, blob)

	return artifact
}

func gpgIndexDescriptor(index []byte) ocispec.Descriptor {
	return ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageIndex,
		Digest:    ocidigest.Digest(digest(index)),
		Size:      int64(len(index)),
	}
}

// gpgPushArtifact stores the empty config, blob and the artifact manifest by
// digest in repo of store.
func gpgPushArtifact(t *testing.T, store StoreConfig, repo string, artifact, blob []byte) {
	t.Helper()

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	baseUrl := "http://" + sess.Addr()

	pushBlob(t, baseUrl, repo, ocispec.DescriptorEmptyJSON.Data)
	pushBlob(t, baseUrl, repo, blob)
	putRepoManifest(t, baseUrl, repo, digest(artifact), ocispec.MediaTypeImageManifest, artifact)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
}
