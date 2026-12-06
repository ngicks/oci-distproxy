package ocidir_test

import (
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

func TestParseRef(t *testing.T) {
	dgst := digest.FromString("manifest")

	for _, tc := range []struct {
		key  string
		want ocidir.Ref
	}{
		{"docker.io/library/ubuntu:24.04", ocidir.Ref{Name: "docker.io/library/ubuntu", Tag: "24.04"}},
		{"docker.io/library/ubuntu:_c", ocidir.Ref{Name: "docker.io/library/ubuntu", Tag: "_c"}},
		{"localhost:5000/app:v1", ocidir.Ref{Name: "localhost:5000/app", Tag: "v1"}},
		{"localhost:5000/app@" + dgst.String(), ocidir.Ref{Name: "localhost:5000/app", Digest: dgst}},
	} {
		got, err := ocidir.ParseRef(tc.key)
		if err != nil || got != tc.want {
			t.Errorf("ParseRef(%q) = %+v, %v, want %+v", tc.key, got, err, tc.want)
		}

		if s := got.String(); s != tc.key {
			t.Errorf("ParseRef(%q).String() = %q", tc.key, s)
		}
	}

	for _, key := range []string{
		"",
		"ubuntu",
		"localhost:5000/app",
		"Ubuntu:v1",
		"ubuntu:..",
		"ubuntu:",
		"ubuntu@sha256:short",
		"ubuntu@" + dgst.Encoded(),
		"@" + dgst.String(),
		":v1",
	} {
		if got, err := ocidir.ParseRef(key); err == nil {
			t.Errorf("ParseRef(%q) = %+v, want an error", key, got)
		}
	}
}
