package distproxy

import (
	"bytes"
	"testing"
)

func TestFarLineWriter(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pieces  []string
		version string
		out     string
	}{
		{
			"line and output",
			[]string{`{"version":"v1"}` + "\npodman output\n"}, "v1", "podman output\n",
		},
		{"line in pieces", []string{`{"vers`, `ion":"v1"}`, "\nab", "c"}, "v1", "abc"},
		{"help of an old binary", []string{"usage: oci-distproxy scp\n", "more help\n"}, "", ""},
		{"no newline", []string{`{"version":"v1"}`}, "", ""},
		{"line without version", []string{"{}\nout\n"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer

			w := &farLineWriter{out: &out}

			for _, p := range tc.pieces {
				if n, err := w.Write([]byte(p)); n != len(p) || err != nil {
					t.Fatalf("Write(%q) = %d, %v", p, n, err)
				}
			}

			var version string
			if w.line != nil {
				version = w.line.Version
			}

			if version != tc.version || out.String() != tc.out {
				t.Errorf("version %q and output %q, want %q and %q",
					version, out.String(), tc.version, tc.out)
			}
		})
	}
}
