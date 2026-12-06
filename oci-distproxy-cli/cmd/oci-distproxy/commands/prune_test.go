package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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

func TestPruneHelpHidesOtherStores(t *testing.T) {
	cmd := rootCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"prune", "--help"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("prune --help: %v", err)
	}

	for _, want := range []string{"--dir", "--layout", "--yes"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("prune --help does not list %s:\n%s", want, stdout.String())
		}
	}

	for _, hidden := range []string{"--tar", "--url", "--url-write", "--stage-dir"} {
		if strings.Contains(stdout.String(), hidden) {
			t.Errorf("prune --help lists %s:\n%s", hidden, stdout.String())
		}
	}
}

func TestPruneRefusesHiddenFlags(t *testing.T) {
	for _, flag := range []string{"--tar=x", "--url=x", "--url-write", "--stage-dir=x"} {
		cmd := rootCmd()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetArgs([]string{
			"prune",
			"--config", filepath.Join(t.TempDir(), "absent.yaml"),
			flag,
			"--layout", "flat",
		})

		flag, _, _ := strings.Cut(flag, "=")

		err := cmd.ExecuteContext(t.Context())
		if err == nil || !strings.Contains(err.Error(), flag+" is set") ||
			!strings.Contains(err.Error(), "--dir") {
			t.Errorf("prune %s: %v, want a refusal that asks for --dir", flag, err)
		}
	}
}
