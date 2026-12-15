package distproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

// TestSessionsSignaturesHeader probes GET /v2/ of the server of each wrapper.
// Only a session that asks for the signatures extension announces it.
func TestSessionsSignaturesHeader(t *testing.T) {
	newCfg := func(t *testing.T) Config {
		t.Helper()

		cfg := DefaultConfig()
		cfg.Store.Dir = t.TempDir()

		return cfg
	}

	for _, tc := range []struct {
		name  string
		probe func(t *testing.T) string
		want  string
	}{
		{
			name: "serve",
			probe: func(t *testing.T) string {
				baseUrl, stop := startServe(t, newCfg(t))
				defer func() { _ = stop() }()

				return signaturesHeader(strings.TrimPrefix(baseUrl, "http://"))
			},
		},
		{
			name: "skopeo copy",
			probe: func(t *testing.T) string {
				cfg := newCfg(t)
				side := &copySide{name: sourceSide, flag: "src", store: cfg.Store, readOnly: true}

				if err := side.start(t.Context(), cfg, io.Discard); err != nil {
					t.Fatal(err)
				}

				defer func() { _ = side.close(t.Context()) }()

				return signaturesHeader(side.sess.Addr())
			},
		},
		{
			name: "gpg",
			probe: func(t *testing.T) string {
				bin, _ := fakeSkopeo(t)
				store, _ := gpgStore(t)
				cfg := gpgTestConfig(store, bin)
				cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}

				v, err := newGpgVerifier(cfg)
				if err != nil {
					t.Fatal(err)
				}

				header := "<not probed>"

				plan := gpgPlan{started: func(sess *Session) {
					rec := httptest.NewRecorder()
					sess.Handler().ServeHTTP(rec,
						httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v2/", nil))
					header = rec.Header().Get(simplesigning.HeaderSupportsSignatures)
				}}

				if _, err := runGpg(t.Context(), cfg, GpgRun{Refs: []string{gpgPortRef}},
					gpgVerifyCommand, true, v, plan); err != nil {
					t.Fatal(err)
				}

				return header
			},
		},
		{
			name: "default session",
			probe: func(t *testing.T) string {
				return signaturesHeader(startTestSession(t, newCfg(t), SessionOption{}).Addr())
			},
		},
		{
			name: "session with signatures",
			probe: func(t *testing.T) string {
				sess := startTestSession(t, newCfg(t), SessionOption{Signatures: true})
				return signaturesHeader(sess.Addr())
			},
			want: "1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.probe(t); got != tc.want {
				t.Errorf("header %s on GET /v2/ = %q, want %q",
					simplesigning.HeaderSupportsSignatures, got, tc.want)
			}
		})
	}
}
