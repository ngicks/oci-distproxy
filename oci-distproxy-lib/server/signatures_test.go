package server_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

func TestServerSignatures(t *testing.T) {
	forEachSignatureLayout(t, registryKinds, testServerSignatures)
}

func testServerSignatures(t *testing.T, cfg server.Config, layout signatureLayout) {
	const (
		repo     = "docker.io/library/busybox"
		sbomType = "application/vnd.example.sbom.v1"
	)

	// A writable server takes the pushes. Each mode below then serves the
	// same store with a server of its own.
	baseUrl, stop := startStoppable(t, cfg)

	img := registrytest.NewImage(t, "signed")
	unsigned := registrytest.NewImage(t, "unsigned")
	other := registrytest.NewImage(t, "not pushed")

	registrytest.Push(t, baseUrl, repo, "signed", img)
	registrytest.Push(t, baseUrl, repo, "unsigned", unsigned)

	contents := map[string]string{
		pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
			signatureLayers("signature one")): "signature one",
		pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
			signatureLayers("signature two")): "signature two",
	}

	pushSignature(t, baseUrl, repo, sbomType, img.Manifest, signatureLayers("an sbom"))

	broken := map[string]string{
		"wrong layer media type": pushSignature(t, baseUrl, repo, simplesigning.ArtifactType,
			img.Manifest, []sigLayer{{registrytest.MediaTypeImageLayer, []byte("tar layer")}}),
		"two layers": pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
			append(signatureLayers("first of two"), signatureLayers("second of two")...)),
		"oversized layer": pushSignature(t, baseUrl, repo, simplesigning.ArtifactType,
			img.Manifest, []sigLayer{{
				simplesigning.LayerMediaType,
				bytes.Repeat([]byte("x"), simplesigning.MaxSignatureSize+1),
			}}),
		"blob missing": pushSignature(t, baseUrl, repo, simplesigning.ArtifactType,
			img.Manifest, signatureLayers("deleted blob")),
	}

	resp, body := registrytest.DeleteBlob(
		t,
		baseUrl,
		repo,
		registrytest.Digest([]byte("deleted blob")),
	)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("DELETE blob: status %d, body %s", resp.StatusCode, body)
	}

	// The index keys an artifact by its own subject, so only a direct entry
	// lists an artifact of another subject under img.
	wrongSubject := pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, other.Manifest,
		signatureLayers("other subject"))
	broken["wrong subject"] = wrongSubject

	if err := cfg.Index.AddReferrer(
		t.Context(), repo, digest.Digest(img.ManifestDigest), digest.Digest(wrongSubject),
	); err != nil {
		t.Fatal(err)
	}

	// The registry refuses both manifests, so linkReferrer stores them past
	// its checks. The oversized one is a well-formed signature artifact.
	unreadable := []string{
		linkReferrer(t, cfg, baseUrl, repo, img.ManifestDigest, append(
			signatureManifest(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
				signatureLayers("padded signature")),
			bytes.Repeat([]byte(" "), simplesigning.MaxManifestSize)...,
		)),
	}

	// An export driver refuses to link a manifest that is no JSON. The
	// fixture therefore exists on the registry layout only.
	if layout.layout == "" {
		unreadable = append(unreadable,
			linkReferrer(t, cfg, baseUrl, repo, img.ManifestDigest, []byte("not json")))
	}

	stop()

	for _, mode := range []struct {
		name string
		cfg  server.Config
	}{
		{name: "writable", cfg: cfg},
		{name: "read-only write-once", cfg: readOnlyWriteOnce(cfg)},
	} {
		t.Run(mode.name, func(t *testing.T) {
			cfg := mode.cfg
			logs := &logRecorder{}
			cfg.Logger = logs.logger()

			assertServerSignatures(t, startServerWith(t, cfg), logs, signatureFixture{
				repo: repo, img: img, unsigned: unsigned, contents: contents,
				broken: broken, unreadable: unreadable,
			})
		})
	}
}

// signatureFixture is what testServerSignatures stored.
type signatureFixture struct {
	repo          string
	img, unsigned registrytest.Image
	// contents maps each good signature artifact to its signature.
	contents map[string]string
	// broken names the signature artifacts that are left out.
	broken map[string]string
	// unreadable are the referrers that are skipped.
	unreadable []string
}

func assertServerSignatures(
	t *testing.T,
	baseUrl string,
	logs *logRecorder,
	f signatureFixture,
) {
	const (
		leftOut = "simplesigning: signature artifact left out"
		skipped = "simplesigning: referrer skipped"
	)

	repo, img, unsigned, contents, broken := f.repo, f.img, f.unsigned, f.contents, f.broken

	t.Run("header on /v2/", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			resp, _ := send(t, method, baseUrl+"/v2/")
			if resp.StatusCode != http.StatusOK ||
				resp.Header.Get(simplesigning.HeaderSupportsSignatures) != "1" {
				t.Errorf(
					"%s /v2/: status %d, header %q, want 200 and 1",
					method,
					resp.StatusCode,
					resp.Header.Get(simplesigning.HeaderSupportsSignatures),
				)
			}
		}

		resp, _ := get(t, baseUrl+"/v2/_catalog")
		if got := resp.Header.Get(simplesigning.HeaderSupportsSignatures); got != "" {
			t.Errorf("GET /v2/_catalog: header %q, want none", got)
		}
	})

	t.Run("signed", func(t *testing.T) {
		logsBefore := countMessage(t, logs, leftOut)
		skippedBefore := countMessage(t, logs, skipped)

		resp, body := getSignatures(t, baseUrl, repo, img.ManifestDigest)
		got := signaturesOf(t, baseUrl, repo, img.ManifestDigest)

		want := slices.Sorted(maps.Keys(contents))

		if len(got) != len(want) {
			t.Fatalf("signatures %+v, want %d", got, len(want))
		}

		for i, d := range want {
			wantName := img.ManifestDigest + "@" + encoded(d)[:32]
			if got[i].SchemaVersion != 2 || got[i].Type != "atomic" || got[i].Name != wantName ||
				string(got[i].Content) != contents[d] {
				t.Errorf("signature %d = %+v, want name %s and content %q",
					i, got[i], wantName, contents[d])
			}

			b64 := base64.StdEncoding.EncodeToString([]byte(contents[d]))
			if !bytes.Contains(body, []byte(`"content":"`+b64+`"`)) {
				t.Errorf("body %s lacks the standard base64 content %s", body, b64)
			}
		}

		if resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type %q", resp.Header.Get("Content-Type"))
		}

		if again := signaturesOf(t, baseUrl, repo, img.ManifestDigest); !slices.EqualFunc(
			got, again, func(a, b signatureJson) bool {
				return a.Name == b.Name && bytes.Equal(a.Content, b.Content)
			},
		) {
			t.Errorf("second response %+v differs from %+v", again, got)
		}

		// The three requests of this subtest each leave out every broken artifact.
		if n := countMessage(t, logs, leftOut) - logsBefore; n != 3*len(broken) {
			t.Errorf("%d warnings %q, want %d", n, leftOut, 3*len(broken))
		}

		if n := countMessage(t, logs, skipped) - skippedBefore; n != 3*len(f.unreadable) {
			t.Errorf("%d warnings %q, want %d", n, skipped, 3*len(f.unreadable))
		}

		for _, e := range logs.entries(t) {
			if (e["msg"] == leftOut || e["msg"] == skipped) && e["level"] != "WARN" {
				t.Errorf("entry %v, want level WARN", e)
			}

			if e["msg"] == skipped && !slices.Contains(f.unreadable, fmt.Sprint(e["referrer"])) {
				t.Errorf("entry %v names another referrer than %v", e, f.unreadable)
			}
		}
	})

	t.Run("HEAD", func(t *testing.T) {
		resp, body := send(t, http.MethodHead,
			baseUrl+"/extensions/v2/"+repo+"/signatures/"+img.ManifestDigest)
		if resp.StatusCode != http.StatusOK || len(body) != 0 {
			t.Errorf(
				"HEAD signatures: status %d, body %q, want 200 and none",
				resp.StatusCode,
				body,
			)
		}
	})

	for _, tc := range []struct{ name, repo, dgst string }{
		{"unsigned", repo, unsigned.ManifestDigest},
		{"unknown digest", repo, registrytest.Digest([]byte("unknown"))},
		{"unknown repository", "docker.io/library/none", img.ManifestDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := getSignatures(t, baseUrl, tc.repo, tc.dgst)
			if resp.StatusCode != http.StatusOK || string(body) != `{"signatures":[]}` {
				t.Errorf("GET signatures: status %d, body %s, want 200 and an empty list",
					resp.StatusCode, body)
			}
		})
	}

	t.Run("invalid", func(t *testing.T) {
		for _, path := range []string{
			repo + "/signatures/sha256:short",
			repo + "/signatures/latest",
			"Docker.IO/Upper/signatures/" + img.ManifestDigest,
		} {
			resp, body := get(t, baseUrl+"/extensions/v2/"+path)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("GET %s: status %d, want 400, body %s", path, resp.StatusCode, body)
			}
		}
	})

	t.Run("writes", func(t *testing.T) {
		for _, method := range []string{http.MethodPut, http.MethodPost, http.MethodDelete} {
			resp, body := send(t, method,
				baseUrl+"/extensions/v2/"+repo+"/signatures/"+img.ManifestDigest)
			if resp.StatusCode != http.StatusMethodNotAllowed ||
				resp.Header.Get("Allow") != "GET, HEAD" {
				t.Errorf("%s signatures: status %d, Allow %q, want 405 and GET, HEAD; body %s",
					method, resp.StatusCode, resp.Header.Get("Allow"), body)
			}
		}

		if got := signaturesOf(t, baseUrl, repo, img.ManifestDigest); len(got) != len(contents) {
			t.Errorf("signatures after the writes: %+v", got)
		}
	})
}

func TestServerSignaturesTooMany(t *testing.T) {
	forEachSignatureLayout(t, []storeKind{dirKind}, testServerSignaturesTooMany)
}

func testServerSignaturesTooMany(t *testing.T, cfg server.Config, _ signatureLayout) {
	const repo = "docker.io/library/busybox"

	baseUrl, stop := startStoppable(t, cfg)

	img := registrytest.NewImage(t, "many signatures")
	registrytest.Push(t, baseUrl, repo, "v1", img)

	for i := range simplesigning.MaxSignatures {
		pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
			signatureLayers(fmt.Sprintf("signature %d", i)))
	}

	// Broken artifacts and other artifact types do not count toward the
	// bound.
	pushSignature(t, baseUrl, repo, "application/vnd.example.sbom.v1", img.Manifest,
		signatureLayers("an sbom"))

	for i := range 3 {
		pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
			[]sigLayer{{registrytest.MediaTypeImageLayer, fmt.Appendf(nil, "tar layer %d", i)}})
	}

	if got := signaturesOf(t, baseUrl, repo, img.ManifestDigest); len(got) !=
		simplesigning.MaxSignatures {
		t.Fatalf("%d signatures, want %d", len(got), simplesigning.MaxSignatures)
	}

	pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
		signatureLayers("one too many"))

	resp, body := getSignatures(t, baseUrl, repo, img.ManifestDigest)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET signatures of %d artifacts: status %d, want 500, body %s",
			simplesigning.MaxSignatures+1, resp.StatusCode, body)
	}

	stop()

	resp, body = getSignatures(t, startServerWith(t, readOnlyWriteOnce(cfg)), repo,
		img.ManifestDigest)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("read-only write-once: GET signatures of %d artifacts: status %d, want 500, "+
			"body %s", simplesigning.MaxSignatures+1, resp.StatusCode, body)
	}
}

// readOnlyWriteOnce returns cfg with ReadOnly and WriteOnce set. A session
// of the podman wrapper serves a pull with both set.
func readOnlyWriteOnce(cfg server.Config) server.Config {
	cfg.ReadOnly = true
	cfg.WriteOnce = true

	if cfg.Tags == nil {
		cfg.Tags = registrylayout.New(cfg.Driver)
	}

	return cfg
}

func TestServerSignaturesOff(t *testing.T) {
	const repo = "docker.io/library/busybox"

	baseUrl := startServerWith(t, newConfig(t, t.TempDir()))

	img := registrytest.NewImage(t, "off")
	registrytest.Push(t, baseUrl, repo, "v1", img)
	pushSignature(t, baseUrl, repo, simplesigning.ArtifactType, img.Manifest,
		signatureLayers("signature"))

	resp, _ := get(t, baseUrl+"/v2/")
	if got := resp.Header.Get(simplesigning.HeaderSupportsSignatures); got != "" {
		t.Errorf("GET /v2/: header %q, want none", got)
	}

	resp, body := getSignatures(t, baseUrl, repo, img.ManifestDigest)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET signatures: status %d, want 404, body %s", resp.StatusCode, body)
	}
}

func TestNewSignaturesWithoutStore(t *testing.T) {
	cfg := newConfig(t, t.TempDir())
	cfg.Signatures = true

	_, err := server.New(t.Context(), cfg)
	if err == nil || !strings.Contains(err.Error(), "Config.Signatures") {
		t.Errorf("New with Signatures and no SignatureStore: %v, want an error", err)
	}
}

func send(t *testing.T, method, u string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, u, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	return registrytest.Do(t, req)
}

func countMessage(t *testing.T, logs *logRecorder, msg string) int {
	t.Helper()

	n := 0

	for _, e := range logs.entries(t) {
		if e["msg"] == msg {
			n++
		}
	}

	return n
}
