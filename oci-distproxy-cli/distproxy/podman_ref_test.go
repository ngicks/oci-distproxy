package distproxy

import (
	"strings"
	"testing"
)

func TestParseImageRef(t *testing.T) {
	for _, tc := range []struct{ ref, repository, stored string }{
		{"docker.io/library/ubuntu:24", "docker.io/library/ubuntu", "docker.io/library/ubuntu:24"},
		{"docker.io/ubuntu", "docker.io/library/ubuntu", "docker.io/library/ubuntu"},
		{"index.docker.io/ubuntu:1", "docker.io/library/ubuntu", "docker.io/library/ubuntu:1"},
		{"localhost/x", "localhost/x", "localhost/x"},
		{"ghcr.io/a/b@sha256:" + hex64, "ghcr.io/a/b", "ghcr.io/a/b@sha256:" + hex64},
		{"10.0.0.1/x:1", "10.0.0.1/x", "10.0.0.1/x:1"},
		{"localhost:5000/x", "localhost:5000/x", "localhost_5000/x"},
		{"10.0.0.1:5000/x", "10.0.0.1:5000/x", "10.0.0.1_5000/x"},
		{"myreg:5000/x:v1", "myreg:5000/x", "myreg_5000/x:v1"},
		{"registry.corp:5000/t/app:v1", "registry.corp:5000/t/app", "registry.corp_5000/t/app:v1"},
		{"Registry.Corp:5000/t/app:v1", "Registry.Corp:5000/t/app", "registry.corp_5000/t/app:v1"},
	} {
		r, err := parseImageRef(tc.ref)
		if err != nil || r.given != tc.ref || r.repository() != tc.repository ||
			r.storedString() != tc.stored {
			t.Errorf("parseImageRef(%q) = %q, %q, %v; want %q, %q",
				tc.ref, r.repository(), r.storedString(), err, tc.repository, tc.stored)
		}
	}

	for ref, want := range map[string]string{
		"[::1]:5000/x":      "an IPv6 registry host is not supported",
		"[::1]/x":           "an IPv6 registry host is not supported",
		"registry.corp:0/x": "invalid port",
		"localhost:05000/x": "invalid port",
	} {
		if _, err := parseImageRef(ref); err == nil || !strings.Contains(err.Error(), want) ||
			!strings.Contains(err.Error(), ref) {
			t.Errorf("parseImageRef(%q) = %v, want an error naming it with %q", ref, err, want)
		}
	}

	for _, ref := range []string{
		"ubuntu", "library/ubuntu", "ubuntu:24.04", "registry/x", "Foo/bar", "",
		"my_org.x/app", "a_b.io/x",
		"registry_5000/x", "[::1]/x", "docker://docker.io/x", "docker.io/x:",
	} {
		if _, err := parseImageRef(ref); err == nil {
			t.Errorf("parseImageRef(%q) = nil error, want a refusal", ref)
		}
	}
}

// hex64 is a valid sha256 hex string.
var hex64 = strings.Repeat("0123456789abcdef", 4)
