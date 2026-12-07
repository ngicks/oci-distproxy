package server_test

import (
	json "encoding/json/v2"
	"net/http"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

// signatureLayout is a layout the signatures extension runs on. An empty
// layout is the registry layout.
type signatureLayout struct {
	name   string
	layout exportlayout.Layout
}

var signatureLayouts = []signatureLayout{
	{name: "registry"},
	{name: "modified-oci", layout: exportlayout.ModifiedOci},
	{name: "flat", layout: exportlayout.Flat},
}

// forEachSignatureLayout runs test with a server config that serves the
// signatures extension on a fresh store of each kind and layout. test gets
// the layout as well.
func forEachSignatureLayout(
	t *testing.T,
	kinds []storeKind,
	test func(t *testing.T, cfg server.Config, layout signatureLayout),
) {
	t.Helper()

	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			for _, l := range signatureLayouts {
				t.Run(l.name, func(t *testing.T) {
					inner := k.newStore(t).inner(t)

					var cfg server.Config
					if l.layout == "" {
						cfg = newConfigOn(inner)
					} else {
						cfg = newExportConfigOn(t, inner, l.layout, false)
					}

					cfg.Signatures = true
					cfg.SignatureStore = registrylayout.New(cfg.Driver)

					test(t, cfg, l)
				})
			}
		})
	}
}

// sigLayer is a layer of a hand-built signature artifact.
type sigLayer struct {
	mediaType string
	content   []byte
}

type sigManifestJson struct {
	SchemaVersion int           `json:"schemaVersion"`
	MediaType     string        `json:"mediaType"`
	ArtifactType  string        `json:"artifactType"`
	Config        sigDescJson   `json:"config"`
	Layers        []sigDescJson `json:"layers"`
	Subject       *sigDescJson  `json:"subject,omitzero"`
}

type sigDescJson struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int    `json:"size"`
}

type signatureListJson struct {
	Signatures []signatureJson `json:"signatures"`
}

type signatureJson struct {
	SchemaVersion int    `json:"schemaVersion"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Content       []byte `json:"content"`
}

// signatureLayers is the one layer of a well-formed signature artifact.
func signatureLayers(content string) []sigLayer {
	return []sigLayer{{mediaType: simplesigning.LayerMediaType, content: []byte(content)}}
}

// pushSignature pushes an artifact of artifactType whose subject is the
// manifest subject and whose layers are layers, and returns its digest.
func pushSignature(
	t *testing.T,
	baseUrl, repo, artifactType string,
	subject []byte,
	layers []sigLayer,
) string {
	t.Helper()

	body := signatureManifest(t, baseUrl, repo, artifactType, subject, layers)
	dgst := registrytest.Digest(body)
	registrytest.PushManifest(t, baseUrl, repo, dgst, registrytest.MediaTypeImageManifest, body)

	return dgst
}

// signatureManifest pushes the blobs of an artifact as pushSignature does,
// and returns its manifest without pushing it.
func signatureManifest(
	t *testing.T,
	baseUrl, repo, artifactType string,
	subject []byte,
	layers []sigLayer,
) []byte {
	t.Helper()

	config := []byte("{}")
	registrytest.PushBlob(t, baseUrl, repo, config)

	m := sigManifestJson{
		SchemaVersion: 2,
		MediaType:     registrytest.MediaTypeImageManifest,
		ArtifactType:  artifactType,
		Config:        sigDesc(registrytest.MediaTypeEmptyJson, config),
		Subject:       new(sigDesc(registrytest.MediaTypeImageManifest, subject)),
	}

	for _, l := range layers {
		registrytest.PushBlob(t, baseUrl, repo, l.content)
		m.Layers = append(m.Layers, sigDesc(l.mediaType, l.content))
	}

	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}

	return body
}

// linkReferrer stores body as a manifest of repo that refers to the manifest
// subject, and returns its digest. The registry checks no part of body: the
// blob goes through the blob API, and the revision link and the referrers
// entry go to the store directly.
func linkReferrer(
	t *testing.T,
	cfg server.Config,
	baseUrl, repo, subject string,
	body []byte,
) string {
	t.Helper()

	registrytest.PushBlob(t, baseUrl, repo, body)

	dgst := digest.FromBytes(body)
	link := "/docker/registry/v2/repositories/" + repo + "/_manifests/revisions/sha256/" +
		dgst.Encoded() + "/link"

	if err := cfg.Driver.PutContent(t.Context(), link, []byte(dgst.String())); err != nil {
		t.Fatalf("put revision link of %s: %v", dgst, err)
	}

	if err := cfg.Index.AddReferrer(t.Context(), repo, digest.Digest(subject), dgst); err != nil {
		t.Fatal(err)
	}

	return dgst.String()
}

func sigDesc(mediaType string, content []byte) sigDescJson {
	return sigDescJson{
		MediaType: mediaType,
		Digest:    registrytest.Digest(content),
		Size:      len(content),
	}
}

// getSignatures requests the signatures of repo@dgst and returns the
// response and its body.
func getSignatures(t *testing.T, baseUrl, repo, dgst string) (*http.Response, []byte) {
	t.Helper()

	return get(t, baseUrl+"/extensions/v2/"+repo+"/signatures/"+dgst)
}

// signaturesOf requests the signatures of repo@dgst and fails the test
// unless the server answers 200 with a JSON list.
func signaturesOf(t *testing.T, baseUrl, repo, dgst string) []signatureJson {
	t.Helper()

	resp, body := getSignatures(t, baseUrl, repo, dgst)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET signatures %s@%s: status %d, body %s", repo, dgst, resp.StatusCode, body)
	}

	if got := resp.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("GET signatures %s@%s: Content-Type %q, want application/json", repo, dgst, got)
	}

	var list signatureListJson
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode signatures %s: %v", body, err)
	}

	return list.Signatures
}
