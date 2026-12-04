package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestPruneCommand(t *testing.T) {
	dir := t.TempDir()
	blob := []byte("blob of an interrupted first push")
	sum := sha256.Sum256(blob)
	name := "sha256_" + hex.EncodeToString(sum[:])

	if err := os.WriteFile(filepath.Join(dir, name), blob, 0o644); err != nil {
		t.Fatal(err)
	}

	item := "floating blob   " + name + "   33 B (33 bytes)\n"

	for _, step := range []struct {
		args []string
		want string
	}{
		{nil, item + "would remove 1 file, 33 B (33 bytes); run again with --yes to remove them\n"},
		{[]string{"--yes"}, item + "removed 1 file, 33 B (33 bytes)\n"},
		{[]string{"--yes"}, "nothing to remove\n"},
	} {
		cmd := rootCmd()

		var stdout bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetArgs(append([]string{
			"prune",
			"--config", filepath.Join(t.TempDir(), "absent.yaml"),
			"--dir", dir,
			"--layout", "flat",
		}, step.args...))

		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("prune %v: %v", step.args, err)
		}

		if stdout.String() != step.want {
			t.Errorf("prune %v: stdout =\n%s\nwant\n%s", step.args, stdout.String(), step.want)
		}
	}

	if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("blob after prune --yes: %v, want it gone", err)
	}
}
