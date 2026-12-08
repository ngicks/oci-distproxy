package commands

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	var stdout bytes.Buffer

	cmd := rootCmd()
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml"), "version"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	// A test binary carries neither a module version nor vcs settings.
	if got := stdout.String(); got != "(devel)\n" {
		t.Errorf("version = %q, want one line", got)
	}

	if err := executePodman(t, "version", "extra"); err == nil ||
		!strings.Contains(err.Error(), "unknown command") {
		t.Errorf("version with an argument = %v, want a usage error", err)
	}
}
