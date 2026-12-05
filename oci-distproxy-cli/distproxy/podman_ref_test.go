package distproxy

import (
	"strings"
	"testing"
)

func TestParseImageRef(t *testing.T) {
	for ref, want := range map[string]string{
		"docker.io/library/ubuntu:24.04":        "docker.io/library/ubuntu",
		"docker.io/ubuntu":                      "docker.io/library/ubuntu",
		"localhost/x":                           "localhost/x",
		"ghcr.io/a/b@sha256:" + hex64:           "ghcr.io/a/b",
		"ghcr.io/a/b:v1@sha256:" + hex64:        "ghcr.io/a/b",
		"10.0.0.1/x:1":                          "10.0.0.1/x",
		"registry.example.com/team/app:release": "registry.example.com/team/app",
	} {
		r, err := parseImageRef(ref)
		if err != nil || r.repository() != want || r.given != ref {
			t.Errorf("parseImageRef(%q) = %q, %v; want %q", ref, r.repository(), err, want)
		}
	}

	for _, ref := range []string{
		"ubuntu", "library/ubuntu", "ubuntu:24.04", "registry/x", "Foo/bar", "",
		"my_org.x/app", "a_b.io/x",
		"localhost:5000/x", "10.0.0.1:5000/x", "[::1]/x", "docker://docker.io/x", "docker.io/x:",
	} {
		if _, err := parseImageRef(ref); err == nil {
			t.Errorf("parseImageRef(%q) = nil error, want a refusal", ref)
		}
	}
}

// hex64 is a valid sha256 hex string.
var hex64 = strings.Repeat("0123456789abcdef", 4)
