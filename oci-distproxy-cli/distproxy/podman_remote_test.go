package distproxy

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeInfoCall = "info --format {{.Host.ServiceIsRemote}}\n"

func TestRunPodmanLocalCheckProceeds(t *testing.T) {
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Podman.Bin = bin

	code, err := RunPodman(t.Context(), cfg, PodmanRun{Args: []string{"version"}})
	if err != nil || code != 0 {
		t.Fatalf("RunPodman with a local podman = %d, %v; want 0, nil", code, err)
	}

	if got := fakeRecord(t, out, "info"); got != fakeInfoCall {
		t.Errorf("info calls = %q, want %q", got, fakeInfoCall)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("wrapped podman calls = %d, want 1", n)
	}
}

func TestPodmanRemoteCheckRefuses(t *testing.T) {
	forms := map[string]func(cfg Config) error{
		"run": func(cfg Config) error {
			_, err := RunPodman(t.Context(), cfg, PodmanRun{Args: []string{"version"}})
			return err
		},
		"pull": func(cfg Config) error {
			_, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
				Refs: []string{"docker.io/library/busybox:1.37.0"},
			})

			return err
		},
		"push": func(cfg Config) error {
			_, err := PodmanPush(t.Context(), cfg, PodmanPushRun{Image: "docker.io/example/app:v1"})
			return err
		},
	}

	for _, tc := range []struct {
		info string
		want []string
	}{
		{"true", []string{
			"runs as a remote client", "registries.conf", "real registries", "CONTAINER_HOST",
		}},
		{"fail", []string{
			"cannot confirm that podman runs locally", "unable to connect to Podman socket",
		}},
		{"maybe", []string{"cannot confirm that podman runs locally", `printed "maybe"`}},
	} {
		for name, run := range forms {
			t.Run(tc.info+"/"+name, func(t *testing.T) {
				tmp := isolateTempDir(t)
				bin, out := fakePodman(t)
				t.Setenv("FAKE_PODMAN_INFO", tc.info)

				cfg := DefaultConfig()
				cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
				cfg.Podman.Bin = bin

				err := run(cfg)
				if err == nil {
					t.Fatal("run = nil error, want the refusal")
				}

				for _, want := range tc.want {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %v, want %q", err, want)
					}
				}

				assertNoPodmanRun(t, tmp, cfg.Store.Dir, out)

				if got := fakeRecord(t, out, "info"); got != fakeInfoCall {
					t.Errorf("info calls = %q, want %q", got, fakeInfoCall)
				}
			})
		}
	}
}

func TestPodmanRemoteCheckTimeout(t *testing.T) {
	tmp := isolateTempDir(t)
	bin, out := fakePodman(t)
	t.Setenv("FAKE_PODMAN_INFO", "hang")

	cfg := DefaultConfig()
	cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
	cfg.Podman.Bin = bin

	start := time.Now()

	_, err := runPodman(t.Context(), cfg, PodmanRun{}, podmanPlan{
		args: func(string, podmanFiles, *Session) ([][]string, error) {
			return [][]string{{"version"}}, nil
		},
		infoTimeout: 200 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "did not answer within 200ms") {
		t.Errorf("runPodman with a hanging podman info = %v, want the timeout refusal", err)
	}

	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("runPodman took %s, want the timeout to end podman info", took)
	}

	assertNoPodmanRun(t, tmp, cfg.Store.Dir, out)
}

func TestPodmanRemoteCheckCanceled(t *testing.T) {
	bin, out := fakePodman(t)
	t.Setenv("FAKE_PODMAN_INFO", "hang")

	cfg := DefaultConfig()
	cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
	cfg.Podman.Bin = bin

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	_, err := RunPodman(ctx, cfg, PodmanRun{Args: []string{"version"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("RunPodman after ctx ended = %v, want the cause of ctx", err)
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("wrapped podman calls = %d, want 0", n)
	}
}

func TestRunPodmanRemoteArgsRefused(t *testing.T) {
	for _, args := range [][]string{
		{"--remote", "version"},
		{"--url", "unix:///x", "version"},
		{"--url=unix:///x", "version"},
		{"--connection", "x", "version"},
		{"-c", "x", "version"},
	} {
		tmp := isolateTempDir(t)
		bin, out := fakePodman(t)

		cfg := DefaultConfig()
		cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
		cfg.Podman.Bin = bin

		_, err := RunPodman(t.Context(), cfg, PodmanRun{Args: args, Stderr: io.Discard})
		if err == nil || !strings.Contains(err.Error(), "remote client") ||
			!strings.Contains(err.Error(), args[0]) {
			t.Errorf("RunPodman %q = %v, want the remote refusal naming the option", args, err)
		}

		assertNoPodmanRun(t, tmp, cfg.Store.Dir, out)

		if _, err := os.Stat(out + ".info"); err == nil {
			t.Errorf("RunPodman %q ran podman info", args)
		}
	}
}

func TestCheckRemoteArgs(t *testing.T) {
	for _, args := range [][]string{
		{"--remote", "version"},
		{"--remote=false", "version"},
		{"-r", "version"},
		{"-rv"},
		{"--url", "x", "version"},
		{"--url=x", "version"},
		{"--host", "x", "version"},
		{"-H", "x", "version"},
		{"--connection", "x", "version"},
		{"--connection=x", "version"},
		{"-c", "x", "version"},
		{"-cx", "version"},
		{"--context", "x", "version"},
		{"--log-level", "debug", "--remote", "version"},
		{"--root=/r", "--syslog", "-r", "version"},
	} {
		if err := checkRemoteArgs(
			args,
		); err == nil ||
			!strings.Contains(err.Error(), "remote client") {
			t.Errorf("checkRemoteArgs(%q) = %v, want the remote refusal", args, err)
		}
	}

	for _, args := range [][]string{
		{"--bogus", "version"},
		{"-x", "version"},
	} {
		if err := checkRemoteArgs(
			args,
		); err == nil ||
			!strings.Contains(err.Error(), "unknown podman option") {
			t.Errorf("checkRemoteArgs(%q) = %v, want the refusal of an unknown option", args, err)
		}
	}

	for _, args := range [][]string{
		{"version"},
		{"run", "--rm", "img", "--remote"},
		{"pull", "-c", "x"},
		{"--log-level", "debug", "run", "--rm", "img", "--url", "x"},
		{"--log-level=debug", "--root", "/r", "-v"},
		{"--log-level", "--remote"},
		{"--", "--remote"},
		{"-", "--remote"},
		{"--help"},
		{"-h"},
	} {
		if err := checkRemoteArgs(args); err != nil {
			t.Errorf("checkRemoteArgs(%q) = %v, want nil", args, err)
		}
	}
}

func TestTailBuffer(t *testing.T) {
	b := &tailBuffer{limit: 4}

	for _, s := range []string{"ab", "cd", "ef", "ghijkl", "m"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}

	if got := b.String(); got != "jklm" {
		t.Errorf("String() = %q, want the last 4 bytes %q", got, "jklm")
	}
}

// assertNoPodmanRun checks that the wrapped podman did not run and that no
// session started: a session creates the missing store directory, and the
// wrapper creates a directory of registries.conf below tmp.
func assertNoPodmanRun(t *testing.T, tmp, storeDir, out string) {
	t.Helper()

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("wrapped podman calls = %d, want 0", n)
	}

	if _, err := os.Stat(storeDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("store directory after the refusal: %v, want none", err)
	}

	if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
		t.Errorf("directories of registries.conf: %v", dirs)
	}
}
