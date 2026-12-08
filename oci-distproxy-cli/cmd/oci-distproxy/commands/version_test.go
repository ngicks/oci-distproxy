package commands

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

func TestVersionCommand(t *testing.T) {
	var stdout bytes.Buffer

	cmd := rootCmd()
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml"), "version"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := stdout.String(); got != distproxy.Version()+"\n" {
		t.Errorf("version = %q, want one line", got)
	}

	if err := executePodman(t, "version", "extra"); err == nil ||
		!strings.Contains(err.Error(), "unknown command") {
		t.Errorf("version with an argument = %v, want a usage error", err)
	}
}
