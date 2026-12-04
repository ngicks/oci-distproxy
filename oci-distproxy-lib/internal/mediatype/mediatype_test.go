package mediatype_test

import (
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/mediatype"
)

const dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"

func TestOfManifest(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"field", `{"mediaType":"` + dockerManifest + `"}`, dockerManifest},
		{"index without field", `{"schemaVersion":2,"manifests":[]}`, mediatype.ImageIndex},
		{"manifest without field", `{"schemaVersion":2,"layers":[]}`, mediatype.ImageManifest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mediatype.OfManifest([]byte(tc.body))
			if err != nil {
				t.Fatalf("OfManifest: %v", err)
			}

			if got != tc.want {
				t.Errorf("OfManifest = %q, want %q", got, tc.want)
			}
		})
	}

	if _, err := mediatype.OfManifest([]byte("not json")); err == nil {
		t.Error("OfManifest(not json): want an error")
	}
}
