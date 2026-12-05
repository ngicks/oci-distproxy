package server_test

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

func readRefSet(t *testing.T, dir string) ocidir.RefSet {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(dir, "refset.json"))
	if err != nil {
		t.Fatalf("read refset.json: %v", err)
	}

	var set ocidir.RefSet
	if err := json.Unmarshal(b, &set); err != nil {
		t.Fatalf("decode refset.json: %v", err)
	}

	return set
}

func stringsOf[S ~string](in []S) []string {
	var out []string
	for _, s := range in {
		out = append(out, string(s))
	}

	return out
}
