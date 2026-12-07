package distproxy

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestGpgRefused(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, _ := gpgStore(t)

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	absent := filepath.Join(t.TempDir(), "absent")
	good := []string{testRepo + ":multi"}

	for _, tc := range []struct {
		name string
		f    gpgFunc
		cfg  func(c *Config)
		refs []string
		want []string
	}{
		{
			name: "sign without key",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Gpg.Sign.Key = "" },
			want: []string{"gpg sign: no signing key", "--key", "OCI_DISTPROXY_GPG_SIGN_KEY"},
		},
		{
			name: "sign with a key id",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Gpg.Sign.Key = "0x01234567" },
			want: []string{`--key: "0x01234567" is no full key fingerprint`},
		},
		{
			name: "sign with a fingerprint that is no hex",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Gpg.Sign.Key = strings.Repeat("G", 40) },
			want: []string{"no full key fingerprint"},
		},
		{
			name: "sign on a read-only server",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Serve.ReadOnly = true },
			want: []string{"serve.read_only is set"},
		},
		{
			name: "sign on a tar store",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Store = StoreConfig{Tar: "/x.tar", Layout: "flat"} },
			want: []string{`tar store "/x.tar" is read-only: gpg sign stores the signatures`},
		},
		{
			name: "sign on a url store",
			f:    GpgSign,
			cfg: func(c *Config) {
				c.Store = StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"}
			},
			want: []string{"set --url-write to sign in it"},
		},
		{
			name: "sign on a missing directory",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Store.Dir = absent },
			want: []string{"does not exist"},
		},
		{
			name: "sign with a missing passphrase file",
			f:    GpgSign,
			cfg:  func(c *Config) { c.Gpg.Sign.PassphraseFile = absent },
			want: []string{"--passphrase-file", "absent"},
		},
		{
			name: "verify without trust",
			f:    GpgVerify,
			want: []string{"gpg verify: no trusted key", "--key-file", "--fingerprint"},
		},
		{
			name: "verify with a missing key file",
			f:    GpgVerify,
			cfg:  func(c *Config) { c.Gpg.Verify.KeyFile = absent },
			want: []string{"--key-file", "absent"},
		},
		{
			name: "verify with a bad fingerprint",
			f:    GpgVerify,
			cfg: func(c *Config) {
				c.Gpg.Verify = GpgVerifyConfig{KeyFile: file, Fingerprints: []string{"abc"}}
			},
			want: []string{`--fingerprint: "abc" is no full key fingerprint`},
		},
		{
			name: "no store",
			f:    GpgVerify,
			cfg:  func(c *Config) { c.Store, c.Gpg.Verify.KeyFile = StoreConfig{Layout: "flat"}, file },
			want: []string{"no store"},
		},
		{
			name: "no ref",
			f:    GpgSign,
			refs: []string{},
			want: []string{"no image ref"},
		},
		{
			name: "unparsable refs",
			f:    GpgSign,
			refs: []string{"ubuntu", good[0], gpgPortRepo + ":v1", "docker://docker.io/x:1"},
			want: []string{
				`"ubuntu" has no registry host`,
				`"` + gpgPortRepo + `:v1" has no registry host`,
				"has a transport prefix",
			},
		},
		{
			name: "no skopeo",
			f:    GpgVerify,
			cfg:  func(c *Config) { c.Gpg.Verify.KeyFile, c.Skopeo.Bin = file, absent },
			want: []string{"skopeo: skopeo executable", "--skopeo-bin"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := gpgTestConfig(store, bin)
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}

			refs := good
			if tc.refs != nil {
				refs = tc.refs
			}

			code, err := tc.f(t.Context(), cfg, GpgRun{Refs: refs})
			if err == nil || code != 0 {
				t.Fatalf("code = %d, err = %v; want a refusal", code, err)
			}

			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q in it", err, want)
				}
			}

			if n := fakeCalls(t, out); n != 0 {
				t.Errorf("skopeo ran %d times", n)
			}

			if _, err := os.Stat(absent); err == nil {
				t.Errorf("%s exists after a refusal", absent)
			}
		})
	}
}

// TestGpgVerifyEmptyFingerprintInConfigFile checks that an empty fingerprint
// of the config file does not widen the trust to every key of the key file.
func TestGpgVerifyEmptyFingerprintInConfigFile(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, _ := gpgStore(t)
	keyFile := writeFile(t, "trusted.gpg", "keys")
	path := writeFile(t, "config.yaml",
		"gpg:\n  verify:\n    key_file: "+keyFile+"\n    fingerprints: [\"\"]\n")

	cfg, _, err := LoadConfig(LoadConfigOption{Path: path, LookupEnv: lookupIn(nil)})
	if err != nil {
		t.Fatal(err)
	}

	cfg.Store, cfg.Skopeo.Bin = store, bin

	code, err := GpgVerify(t.Context(), cfg, GpgRun{Refs: []string{testRepo + ":multi"}})
	if err == nil || code != 0 || !strings.Contains(err.Error(), `"" is no full key fingerprint`) {
		t.Errorf("GpgVerify = %d, %v; want the empty fingerprint refused", code, err)
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("skopeo ran %d times", n)
	}
}

func TestGpgImage(t *testing.T) {
	const d = "sha256:0000000000000000000000000000000000000000000000000000000000000001"

	for _, tc := range []struct {
		ref, identity, stored, read string
	}{
		{
			// The reference grammar gives a ref without tag and digest the
			// default tag latest. The identity and the stored tag name it.
			"docker.io/library/busybox", "docker.io/library/busybox:latest",
			"docker.io/library/busybox", "latest",
		},
		{"docker.io/busybox:1", "docker.io/library/busybox:1", "docker.io/library/busybox", "1"},
		{gpgPortRef, gpgPortRef, gpgPortRepo, "v1"},
		{"registry.corp:5000/team/app@" + d, "registry.corp:5000/team/app@" + d, gpgPortRepo, d},
		{"quay.io/a/b:v1@" + d, "quay.io/a/b:v1@" + d, "quay.io/a/b", d},
	} {
		imgs, err := parseGpgImages([]string{tc.ref})
		if err != nil {
			t.Fatal(err)
		}

		want := gpgImage{given: tc.ref, identity: tc.identity, stored: tc.stored, read: tc.read}
		if imgs[0] != want {
			t.Errorf("parseGpgImages(%q) = %+v, want %+v", tc.ref, imgs[0], want)
		}
	}
}

func TestGpgNormalizeFingerprint(t *testing.T) {
	for _, in := range []string{
		gpgTestKey,
		strings.ToLower(gpgTestKey),
		"0x" + strings.ToLower(gpgTestKey),
		"0123 4567 89AB CDEF 0123  4567 89AB CDEF 0123 4567",
	} {
		if got, err := normalizeFingerprint(in); err != nil || got != gpgTestKey {
			t.Errorf("normalizeFingerprint(%q) = %q, %v; want %q", in, got, err, gpgTestKey)
		}
	}

	v5 := strings.Repeat("AB", 32)
	if got, err := normalizeFingerprint(v5); err != nil || got != v5 {
		t.Errorf("normalizeFingerprint(v5) = %q, %v", got, err)
	}

	for _, in := range []string{"", "01234567", gpgTestKey + "0", strings.Repeat("Z", 40)} {
		if _, err := normalizeFingerprint(in); err == nil {
			t.Errorf("normalizeFingerprint(%q) = nil error, want one", in)
		}
	}
}

func TestGpgSignArgs(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, img := gpgStore(t)

	pass := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(pass, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := gpgTestConfig(store, bin)
	cfg.Gpg.Sign.Key = "0x" + strings.ToLower(gpgTestKey)
	cfg.Gpg.Sign.PassphraseFile = pass

	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	byDigest := "registry.corp:5000/team/app@" + digest(img.platform)
	report := runGpgTest(t, GpgSign, cfg, []string{gpgPortRef, byDigest}, 0)

	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("temporary directory holds %v, %v after the run; want nothing", entries, err)
	}

	for _, want := range []string{
		"signed " + gpgPortRef + ": 3 manifests signed, 0 already signed\n",
		"signed " + byDigest + ": 1 manifests signed, 0 already signed\n",
		"gpg sign: 2 of 2 refs signed, 0 failed\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report:\n%s\nwant %q", report, want)
		}
	}

	type call struct{ manifest, identity string }

	var calls []call

	for _, argv := range fakeArgvs(t, out) {
		// The platform manifest has a signature for gpgPortRef when the
		// digest ref comes, which standalone-verify rejects for the digest ref.
		if argv[0] == "standalone-verify" && argv[2] == byDigest && argv[3] == gpgTestKey {
			continue
		}

		if len(argv) != 8 || argv[0] != "standalone-sign" || argv[3] != gpgTestKey ||
			argv[4] != "-o" || argv[6] != "--passphrase-file" || argv[7] != pass {
			t.Errorf("argv = %q, want standalone-sign MANIFEST IDENTITY %s -o SIG "+
				"--passphrase-file %s", argv, gpgTestKey, pass)

			continue
		}

		calls = append(calls, call{filepath.Base(argv[1]), argv[2]})
	}

	want := []call{
		{manifestFile(img.index), gpgPortRef},
		{manifestFile(testManifest()), gpgPortRef},
		{manifestFile(img.platform), gpgPortRef},
		{manifestFile(img.platform), byDigest},
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}

	// The by-digest signature is a second signature of the platform manifest.
	if n := len(gpgSignatures(t, store, gpgPortRepo, img.platform)); n != 2 {
		t.Errorf("platform manifest has %d signatures, want 2", n)
	}
}

func TestGpgSignArtifact(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":multi"

	runGpgTest(t, GpgSign, cfg, []string{ref}, 0)

	for _, m := range img.manifests() {
		descs := gpgSignatures(t, store, testRepo, m)
		if len(descs) != 1 {
			t.Fatalf("manifest %s has %d signatures, want 1", digest(m), len(descs))
		}

		body := readArtifact(t, store, testRepo, descs[0].Digest)

		var got ocispec.Manifest
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}

		var probe struct {
			MediaType string `json:"mediaType"`
		}

		if err := json.Unmarshal(m, &probe); err != nil {
			t.Fatal(err)
		}

		sig := "fakesig|" + testRepo + ":multi|" + gpgTestKey + "|" + string(m)

		switch {
		case got.SchemaVersion != 2 || got.MediaType != ocispec.MediaTypeImageManifest:
			t.Errorf(
				"artifact %s: schema %d, media type %q",
				body,
				got.SchemaVersion,
				got.MediaType,
			)
		case got.ArtifactType != SignatureArtifactType:
			t.Errorf("artifact type = %q", got.ArtifactType)
		case got.Config.MediaType != ocispec.MediaTypeEmptyJSON ||
			got.Config.Digest != ocispec.DescriptorEmptyJSON.Digest || got.Config.Size != 2 ||
			string(got.Config.Data) != "{}":
			t.Errorf("config = %+v, want the empty descriptor", got.Config)
		case len(got.Layers) != 1 || got.Layers[0].MediaType != SignatureLayerMediaType ||
			got.Layers[0].Digest != ocidigest.FromString(sig) ||
			got.Layers[0].Size != int64(len(sig)):
			t.Errorf("layers = %+v, want the signature", got.Layers)
		case got.Subject == nil || got.Subject.Digest != ocidigest.Digest(digest(m)) ||
			got.Subject.Size != int64(len(m)) || got.Subject.MediaType != probe.MediaType:
			t.Errorf("subject = %+v, want the manifest %s", got.Subject, digest(m))
		case got.Annotations[SignatureReferenceAnnotation] != ref ||
			got.Annotations[SignatureFingerprintAnnotation] != gpgTestKey ||
			len(got.Annotations) != 2:
			t.Errorf("annotations = %v", got.Annotations)
		}

		if want, err := signatureArtifact(
			ocispec.Descriptor{
				MediaType: probe.MediaType,
				Digest:    got.Subject.Digest,
				Size:      got.Subject.Size,
			},
			[]byte(sig),
			ref,
			gpgTestKey,
		); err != nil || string(want) != string(body) {
			t.Errorf("stored artifact:\n%s\nwant the bytes of signatureArtifact:\n%s", body, want)
		}
	}

	calls := fakeCalls(t, out)

	report := runGpgTest(t, GpgSign, cfg, []string{ref}, 0)
	if !strings.Contains(report, "signed "+ref+": 0 manifests signed, 3 already signed") {
		t.Errorf("report:\n%s\nwant 3 already signed", report)
	}

	for _, argv := range fakeArgvs(t, out)[calls:] {
		if argv[0] != "standalone-verify" || slices.Contains(argv, "--public-key-file") ||
			argv[2] != ref || argv[3] != gpgTestKey {
			t.Errorf(
				"argv of the second sign = %q, want standalone-verify against the keyring",
				argv,
			)
		}
	}

	for _, m := range img.manifests() {
		if n := len(gpgSignatures(t, store, testRepo, m)); n != 1 {
			t.Errorf("manifest %s has %d signatures after the second sign, want 1", digest(m), n)
		}
	}
}

func TestGpgVerify(t *testing.T) {
	bin, out := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":multi"

	runGpgTest(t, GpgSign, cfg, []string{ref, gpgPortRef}, 0)

	keyFile := filepath.Join(t.TempDir(), "trusted.gpg")
	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The same index under another tag.
	sess := startTestSession(t, storeOnly(store), SessionOption{})
	putRepoManifest(
		t,
		"http://"+sess.Addr(),
		testRepo,
		"other",
		ocispec.MediaTypeImageIndex,
		img.index,
	)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name         string
		keyFile      string
		fingerprints []string
		refs         []string
		wantCode     int
		// trusted is the fingerprint argument of standalone-verify after the
		// identity. Empty skips the check.
		trusted string
		want    []string
	}{
		{
			name:    "key file",
			keyFile: keyFile,
			refs:    []string{ref, gpgPortRef},
			trusted: "any",
			want: []string{
				"verified " + ref + ": 3 manifests\n", "verified " + gpgPortRef + ": 3 manifests\n",
				"gpg verify: 2 of 2 refs verified, 0 failed\n",
			},
		},
		{
			name:         "key file narrowed",
			keyFile:      keyFile,
			fingerprints: []string{gpgOtherKey, strings.ToLower(gpgTestKey)},
			refs:         []string{ref},
			trusted:      gpgOtherKey + "," + gpgTestKey,
			want:         []string{"verified " + ref + ": 3 manifests\n"},
		},
		{
			name:         "keyring",
			fingerprints: []string{gpgTestKey},
			refs:         []string{ref},
			trusted:      gpgTestKey,
			want:         []string{"verified " + ref + ": 3 manifests\n"},
		},
		{
			name:         "untrusted key",
			fingerprints: []string{gpgOtherKey},
			refs:         []string{ref},
			wantCode:     1,
			want: []string{
				"failed " + ref + ":\n  " + digest(img.index) +
					": verifying signature: fake rejection\n",
				"gpg verify: 0 of 1 refs verified, 1 failed\n",
			},
		},
		{
			name:     "another tag",
			keyFile:  keyFile,
			refs:     []string{testRepo + ":other", ref},
			wantCode: 1,
			want: []string{
				"failed " + testRepo + ":other:\n  " + digest(img.index) + ": verifying signature",
				"verified " + ref + ": 3 manifests\n",
				"gpg verify: 1 of 2 refs verified, 1 failed\n",
			},
		},
		{
			name:     "missing image",
			keyFile:  keyFile,
			refs:     []string{"docker.io/library/none:v1", ref},
			wantCode: 1,
			want: []string{
				"failed docker.io/library/none:v1:\n  manifest docker.io/library/none:v1",
				"verified " + ref + ": 3 manifests\n",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := fakeCalls(t, out)

			c := cfg
			c.Gpg = GpgConfig{
				Verify: GpgVerifyConfig{KeyFile: tc.keyFile, Fingerprints: tc.fingerprints},
			}

			report := runGpgTest(t, GpgVerify, c, tc.refs, tc.wantCode)
			for _, want := range tc.want {
				if !strings.Contains(report, want) {
					t.Errorf("report:\n%s\nwant %q", report, want)
				}
			}

			var keyFileArgs []string
			if tc.keyFile != "" {
				keyFileArgs = []string{"--public-key-file", tc.keyFile}
			}

			for _, argv := range fakeArgvs(t, out)[calls:] {
				n := len(keyFileArgs)
				if argv[0] != "standalone-verify" || len(argv) != n+5 ||
					!slices.Equal(argv[1:n+1], keyFileArgs) ||
					tc.trusted != "" && argv[n+3] != tc.trusted {
					t.Errorf("argv = %q, want standalone-verify %q MANIFEST IDENTITY %q SIG",
						argv, keyFileArgs, tc.trusted)
				}
			}
		})
	}
}

func TestGpgPartlySigned(t *testing.T) {
	bin, _ := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":multi"
	platform := ocidigest.Digest(digest(img.platform))

	// The fake fails the calls on the manifest file of the platform manifest.
	t.Setenv("FAKE_SKOPEO_FAIL", platform.Encoded())

	report := runGpgTest(t, GpgSign, cfg, []string{ref, gpgPortRef}, 1)
	for _, want := range []string{
		"failed " + ref + ": " + platform.String() + ": fake failure\n",
		"failed " + gpgPortRef + ": " + platform.String() + ": fake failure\n",
		"gpg sign: 0 of 2 refs signed, 2 failed\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report:\n%s\nwant %q", report, want)
		}
	}

	t.Setenv("FAKE_SKOPEO_FAIL", "")

	cfg.Gpg = GpgConfig{Verify: GpgVerifyConfig{Fingerprints: []string{gpgTestKey}}}

	report = runGpgTest(t, GpgVerify, cfg, []string{ref}, 1)

	want := "failed " + ref + ":\n  " + platform.String() + ": no signature\n"
	if !strings.Contains(report, want) || strings.Count(report, "\n  ") != 1 {
		t.Errorf("report:\n%s\nwant only %q", report, want)
	}
}

func TestGpgSignFailingRef(t *testing.T) {
	bin, _ := fakeSkopeo(t)
	store, _ := gpgStore(t)
	cfg := gpgTestConfig(store, bin)

	missing := "docker.io/library/none:v1"

	report := runGpgTest(t, GpgSign, cfg, []string{testRepo + ":multi", missing, gpgPortRef}, 1)
	for _, want := range []string{
		"signed " + testRepo + ":multi: 3 manifests signed",
		"failed " + missing + ": manifest " + missing + ": GET",
		"signed " + gpgPortRef + ": 3 manifests signed",
		"gpg sign: 2 of 3 refs signed, 1 failed\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report:\n%s\nwant %q", report, want)
		}
	}
}

func TestGpgVerifyOversizedSignature(t *testing.T) {
	bin, _ := fakeSkopeo(t)
	store, img := gpgStore(t)
	cfg := gpgTestConfig(store, bin)
	ref := testRepo + ":multi"

	runGpgTest(t, GpgSign, cfg, []string{ref}, 0)

	// A second signature of the index whose blob is above the limit.
	big := make([]byte, maxSignatureSize+1)
	subject := ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageIndex,
		Digest:    ocidigest.Digest(digest(img.index)),
		Size:      int64(len(img.index)),
	}

	artifact, err := signatureArtifact(subject, big, ref, gpgTestKey)
	if err != nil {
		t.Fatal(err)
	}

	sess := startTestSession(t, storeOnly(store), SessionOption{})
	baseUrl := "http://" + sess.Addr()
	pushBlob(t, baseUrl, testRepo, big)
	putRepoManifest(
		t,
		baseUrl,
		testRepo,
		digest(artifact),
		ocispec.MediaTypeImageManifest,
		artifact,
	)

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Gpg = GpgConfig{Verify: GpgVerifyConfig{Fingerprints: []string{gpgTestKey}}}

	report := runGpgTest(t, GpgVerify, cfg, []string{ref}, 1)
	if !strings.Contains(report, digest(img.index)+": signature "+digest(artifact)) ||
		!strings.Contains(report, "above the limit") {
		t.Errorf("report:\n%s\nwant the index failed for the oversized signature", report)
	}
}

func TestGpgSignatureBlobCapped(t *testing.T) {
	small := []byte("signature")
	desc := ocispec.Descriptor{Digest: ocidigest.FromBytes(small), Size: int64(len(small))}

	for _, tc := range []struct {
		name string
		body []byte
		want string
	}{
		{"more than the limit", make([]byte, maxSignatureSize+1), "serves more than"},
		{"another blob", []byte("signaturX"), "do not match"},
		{"longer than the descriptor", []byte("signature!"), "do not match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := stubRegistry{"/v2/repo/blobs/" + desc.Digest.String(): {body: tc.body}}

			_, err := storeClient{h: stub, repo: "repo"}.blob(t.Context(), desc)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("blob = %v, want %q", err, tc.want)
			}
		})
	}

	stub := stubRegistry{"/v2/repo/blobs/" + desc.Digest.String(): {body: small}}
	if got, err := (storeClient{h: stub, repo: "repo"}).blob(t.Context(), desc); err != nil ||
		string(got) != string(small) {
		t.Errorf("blob = %q, %v; want %q", got, err, small)
	}
}

func TestGpgSkopeoReason(t *testing.T) {
	for _, tc := range []struct {
		output string
		want   string
	}{
		{"Error: verifying signature: no key\n", "verifying signature: no key"},
		{"warn\nError: first\nError: last\n\n", "last"},
		{"time=x level=fatal\n", "skopeo exited with 2"},
	} {
		if got := skopeoReason(tc.output, 2); got != tc.want {
			t.Errorf("skopeoReason(%q) = %q, want %q", tc.output, got, tc.want)
		}
	}
}

// readArtifact returns the manifest d of repo in store.
func readArtifact(t *testing.T, store StoreConfig, repo string, d ocidigest.Digest) []byte {
	t.Helper()

	sess := startTestSession(t, storeOnly(store), SessionOption{ReadOnly: true})
	defer sess.Close()

	return readManifest(t, sess.Handler(), repo, d.String())
}
