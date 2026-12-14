//go:build linux || darwin

package commands

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/fakessh"
)

// readmeSshSections are the sections of README.md whose commands
// readmeSshRuns runs.
var readmeSshSections = []string{"SSH stores", "Scp"}

// readmeSshRun is one run of a command of readmeSshSections.
type readmeSshRun struct {
	name string
	// command is a line of a sh block of the sections, run by sh as written.
	command string
	// far holds lines of fakessh.EnvFar beside the cache and the podman pool
	// of the far node. It may name the directory of the run as {empty}.
	far []string
	// env holds NAME=VALUE pairs of the environment of the run.
	env []string
	// code is the exit code of the run.
	code int
	// ssh is the number of ssh commands that the run starts.
	ssh int
	// text holds lines of text blocks of the sections that the run prints
	// on stderr.
	text []string
}

// readmeSshRuns run in this order, so that each finds the images that the
// runs before it moved.
var readmeSshRuns = []readmeSshRun{
	{
		name:    "scp pull",
		command: "oci-distproxy scp pull build-host docker.io/example/app:v1",
		ssh:     3,
		text: []string{
			`note: podman of this node uses the storage driver "vfs" and pulls whole layers: ` +
				`a partial pull needs the driver overlay and enable_partial_images = "true" ` +
				`in the pull_options of storage.conf`,
		},
	},
	{
		name:    "podman push --ssh",
		command: "oci-distproxy podman push --ssh build-host:oci-store docker.io/example/app:v1",
		ssh:     2,
	},
	{
		name:    "podman pull --ssh",
		command: "oci-distproxy podman pull --ssh build-host:oci-store docker.io/example/app:v1",
		ssh:     2,
	},
	{
		name: "podman pull --ssh --remote-bin",
		command: "oci-distproxy podman pull --ssh build-host:oci-store " +
			"--remote-bin bin/oci-distproxy docker.io/example/app:v1",
		ssh: 2,
	},
	{
		name: "scp push",
		command: "oci-distproxy scp push build-host docker.io/example/app:v1 docker.io/example/db:v2 " +
			"-- --quiet",
		ssh: 5,
	},
	{
		name:    "far node without oci-distproxy",
		command: "oci-distproxy podman push --ssh build-host:oci-store docker.io/example/app:v1",
		far:     []string{"PATH={empty}"},
		code:    125,
		ssh:     1,
		text: []string{
			`error: podman: start session: store hold on build-host: the far node build-host ` +
				`has no executable oci-distproxy "oci-distproxy" (exit status 127): ` +
				`install oci-distproxy there or set --remote-bin or scp.remote_bin`,
		},
	},
	{
		name:    "far node without SFTP",
		command: "oci-distproxy podman pull --ssh build-host:oci-store docker.io/example/app:v1",
		env:     []string{fakessh.EnvNoSftp + "=1"},
		code:    125,
		ssh:     2,
		text: []string{
			"subsystem request failed on channel 0",
			`error: podman: start session: sftp session on build-host: no SFTP session ` +
				`(exit status 255): the far node may have no SFTP subsystem: EOF`,
		},
	},
}

// TestReadmeSshCommandsMatchRuns keeps readmeSshRuns and the sections of
// README.md about ssh equal: every command of a sh block and every line of a
// text block has a run, and every run has its command and its text there.
func TestReadmeSshCommandsMatchRuns(t *testing.T) {
	commands, text := readmeSshBlocks(t)

	if len(commands) == 0 || len(text) == 0 {
		t.Fatalf("the sections %q hold %d commands and %d lines of output, want some of each",
			readmeSshSections, len(commands), len(text))
	}

	var runCommands, runText []string

	for _, run := range readmeSshRuns {
		runCommands = append(runCommands, run.command)
		runText = append(runText, run.text...)
	}

	for _, c := range commands {
		if !slices.Contains(runCommands, c) {
			t.Errorf("README command %q has no run in readmeSshRuns", c)
		}
	}

	for _, c := range runCommands {
		if !slices.Contains(commands, c) {
			t.Errorf("command %q of readmeSshRuns is missing from README", c)
		}
	}

	for _, l := range text {
		if !slices.Contains(runText, l) {
			t.Errorf("README output line %q has no run in readmeSshRuns", l)
		}
	}

	for _, l := range runText {
		if !slices.Contains(text, l) {
			t.Errorf("output line %q of readmeSshRuns is missing from README", l)
		}
	}

	for _, c := range commands {
		for word := range strings.FieldsSeq(c) {
			if !strings.HasPrefix(word, "docker.io/") {
				continue
			}

			if _, tag, ok := strings.Cut(word[strings.LastIndexByte(word, '/'):], ":"); !ok ||
				tag == "latest" {
				t.Errorf("README command %q names %s without a tag other than latest", c, word)
			}
		}
	}
}

// TestReadmeSshRuns runs the commands of the sections of README.md about ssh
// through sh, as written, with the fake ssh and two private podman pools.
// The far node runs the commands in the directory of the test, which stands
// for the login directory of the far user.
func TestReadmeSshRuns(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	requirePodman(t)

	localPool := os.Getenv("CONTAINERS_STORAGE_CONF")

	isolatePodmanStorage(t)

	farPool := os.Getenv("CONTAINERS_STORAGE_CONF")

	f := newFakeSsh(t)
	login, empty := t.TempDir(), t.TempDir()

	if err := os.Mkdir(filepath.Join(login, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(f.farBin, filepath.Join(login, "bin", farBinName)); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CONTAINERS_STORAGE_CONF", farPool)
	importPodmanImage(t, "docker.io/example/app:v1", "readme app")
	t.Setenv("CONTAINERS_STORAGE_CONF", localPool)
	importPodmanImage(t, "docker.io/example/db:v2", "readme db")

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("PATH", strings.Join(
		[]string{filepath.Dir(f.bin), f.farDir, os.Getenv("PATH")}, string(os.PathListSeparator),
	))

	farCache := t.TempDir()

	for _, run := range readmeSshRuns {
		if err := os.Remove(f.pids); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}

		far := append([]string{
			"CONTAINERS_STORAGE_CONF=" + farPool, "XDG_CACHE_HOME=" + farCache,
		}, run.far...)
		farEnv := fakessh.EnvFar + "=" +
			strings.ReplaceAll(strings.Join(far, "\n"), "{empty}", empty)

		var stderr bytes.Buffer

		cmd := exec.Command("sh", "-c", run.command)
		cmd.Dir = login
		cmd.Stderr = &stderr
		cmd.Env = slices.Concat(os.Environ(), []string{farEnv}, run.env)

		code := 0

		if err := cmd.Run(); err != nil {
			exit, ok := errors.AsType[*exec.ExitError](err)
			if !ok {
				t.Fatalf("%s: %v", run.name, err)
			}

			code = exit.ExitCode()
		}

		if code != run.code {
			t.Fatalf("%s: %q exited with %d, want %d; stderr:\n%s",
				run.name, run.command, code, run.code, stderr.String())
		}

		lines := strings.Split(stderr.String(), "\n")
		for _, l := range run.text {
			if !slices.Contains(lines, l) {
				t.Errorf("%s: stderr lacks the line\n%s\nstderr:\n%s", run.name, l, stderr.String())
			}
		}

		f.assertGone(t, run.ssh)
	}

	t.Setenv("CONTAINERS_STORAGE_CONF", farPool)

	for _, ref := range []string{"docker.io/example/app:v1", "docker.io/example/db:v2"} {
		if !podmanImageExists(t, ref) {
			t.Errorf("the far pool holds no %s", ref)
		}
	}
}

// readmeSshBlocks returns the commands of the sh blocks and the lines of
// the text blocks of readmeSshSections. A command continued with a
// backslash is one command.
func readmeSshBlocks(t *testing.T) (commands, text []string) {
	t.Helper()

	readme, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range readmeSshSections {
		_, section, ok := strings.Cut(string(readme), "\n## "+name+"\n")
		if !ok {
			t.Fatalf("README.md has no section %q", name)
		}

		section, _, _ = strings.Cut(section, "\n## ")

		var (
			block   string
			pending string
		)

		for l := range strings.Lines(section) {
			l = strings.TrimSuffix(l, "\n")

			switch {
			case strings.HasPrefix(l, "```") && block == "":
				block = strings.TrimPrefix(l, "```")
			case strings.HasPrefix(l, "```"):
				block = ""
			case block == "sh" && strings.HasSuffix(l, `\`):
				pending += strings.TrimSuffix(l, `\`)
			case block == "sh":
				commands = append(commands, strings.Join(strings.Fields(pending+l), " "))
				pending = ""
			case block == "text":
				text = append(text, l)
			}
		}
	}

	return commands, text
}
