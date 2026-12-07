package distproxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/podmanconf"
)

func TestRunPodmanFake(t *testing.T) {
	tmp := isolateTempDir(t)
	dir := multiHostStore(t)
	bin, out := fakePodman(t)

	t.Setenv("CONTAINERS_REGISTRIES_CONF_OVERRIDE", "/override.conf")
	t.Setenv("CONTAINERS_REGISTRIES_CONF", "/parent.conf")
	t.Setenv("FAKE_PODMAN_OTHER", "kept value")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin

	args := []string{
		"run",
		"--rm",
		"arg with  spaces",
		"--",
		"-x",
		"--flag=a b",
		"",
		"docker.io/library/ubuntu:v1",
	}

	for _, want := range []int{0, 3, 125} {
		t.Setenv("FAKE_PODMAN_EXIT", strconv.Itoa(want))

		code, err := RunPodman(t.Context(), cfg, PodmanRun{Args: args, Stderr: io.Discard})
		if err != nil || code != want {
			t.Fatalf("RunPodman exit %d = %d, %v; want %d, nil", want, code, err, want)
		}

		if got := fakeArgv(t, out); !slices.Equal(got, args) {
			t.Errorf("argv = %q, want %q", got, args)
		}

		env := fakeRecord(t, out, "env")
		for _, line := range []string{
			"override=<unset>", "other=kept value", "drwx------", "-rw-------",
		} {
			if !strings.Contains(env, line+"\n") {
				t.Errorf("environment of podman:\n%s\nwant line %q", env, line)
			}
		}

		if strings.Contains(env, "/parent.conf") {
			t.Errorf("environment of podman:\n%s\nwant no registries.conf of the parent", env)
		}

		conf := fakeRecord(t, out, "conf")
		addr := confAddr(t, conf)

		want, err := podmanconf.Registries(addr, []string{"docker.io", "ghcr.io", "localhost"})
		if err != nil {
			t.Fatal(err)
		}

		if conf != want {
			t.Errorf(
				"registries.conf differs from Registries(%q, the three hosts):\n%s",
				addr,
				conf,
			)
		}

		assertRefused(t, addr)

		if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
			t.Errorf("directories of registries.conf after RunPodman: %v", dirs)
		}
	}
}

func TestRunPodmanStdin(t *testing.T) {
	bin, _ := fakePodman(t)
	t.Setenv("FAKE_PODMAN_STDIN", "1")

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Podman.Bin = bin

	var stdout bytes.Buffer

	code, err := RunPodman(t.Context(), cfg, PodmanRun{
		Args:   []string{"load"},
		Stdin:  strings.NewReader("image bytes\n"),
		Stdout: &stdout,
	})
	if err != nil || code != 0 {
		t.Fatalf("RunPodman = %d, %v", code, err)
	}

	if stdout.String() != "image bytes\n" {
		t.Errorf("stdout = %q, want stdin echoed", stdout.String())
	}
}

func TestRunPodmanMissingBin(t *testing.T) {
	tmp := isolateTempDir(t)
	missing := filepath.Join(t.TempDir(), "store")

	absent := filepath.Join(t.TempDir(), "absent-podman")

	for _, bin := range []string{absent, "absent-podman-bin", ""} {
		cfg := DefaultConfig()
		cfg.Store.Dir = missing
		cfg.Podman.Bin = bin

		_, err := RunPodman(t.Context(), cfg, PodmanRun{Args: []string{"version"}})
		if err == nil || !strings.Contains(err.Error(), "--podman-bin") ||
			!strings.Contains(err.Error(), bin) {
			t.Errorf(
				"RunPodman with podman.bin %q = %v, want an error naming it and --podman-bin",
				bin,
				err,
			)
		}
	}

	// A session would have created the store directory.
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("store directory after a missing podman: %v, want none", err)
	}

	if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
		t.Errorf("directories of registries.conf: %v", dirs)
	}
}

func TestRunPodmanNoArgs(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()

	if _, err := RunPodman(t.Context(), cfg, PodmanRun{}); err == nil {
		t.Error("RunPodman without arguments = nil error, want an error")
	}
}

func TestRunPodmanStoreError(t *testing.T) {
	tmp := isolateTempDir(t)
	bin, out := fakePodman(t)

	cfg := DefaultConfig()
	cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
	cfg.Podman.Bin = bin

	_, err := RunPodman(t.Context(), cfg, PodmanRun{Args: []string{"version"}, ReadOnly: true})
	if err == nil || !strings.Contains(err.Error(), cfg.Store.Dir) {
		t.Errorf("RunPodman on a missing read-only store = %v, want an error naming it", err)
	}

	if _, err := os.Stat(out + ".argv"); err == nil {
		t.Error("podman ran although the store did not open")
	}

	if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
		t.Errorf("directories of registries.conf: %v", dirs)
	}
}

func TestRunPodmanSignal(t *testing.T) {
	const termGrace = 300 * time.Millisecond

	for _, tc := range []struct {
		name       string
		env        []string
		killGrace  time.Duration
		wantCode   int
		wantSignal string
	}{
		{"term handled", []string{"FAKE_PODMAN_SLEEP"}, 10 * time.Second, 7, "TERM\n"},
		{"term ends the process", []string{"FAKE_PODMAN_EXEC_SLEEP"}, 10 * time.Second, 143, ""},
		{
			"term ignored", []string{"FAKE_PODMAN_SLEEP", "FAKE_PODMAN_IGNORE_TERM"},
			300 * time.Millisecond, 137, "TERM\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := isolateTempDir(t)
			bin, out := fakePodman(t)

			for _, name := range tc.env {
				// The sleep outlives a killed script, so it stays short.
				t.Setenv(name, "5")
			}

			cfg := DefaultConfig()
			cfg.Store.Dir = t.TempDir()
			cfg.Podman.Bin = bin

			ctx, cancel := context.WithCancel(t.Context())

			// The server must keep serving after ctx ended, until podman
			// exits. A fake podman that never starts makes runPodman
			// return at once with the wrong exit code.
			servedAfterCancel := make(chan string, 1)

			go func() {
				defer close(servedAfterCancel)

				if !waitForFile(out + ".started") {
					cancel()
					return
				}

				cancel()
				time.Sleep(termGrace / 3)

				conf, err := os.ReadFile(out + ".conf")
				if err != nil {
					return
				}

				m := sessionAddrRegexp.FindStringSubmatch(string(conf))
				if m != nil && !refused(m[1]) {
					servedAfterCancel <- m[1]
				}
			}()

			start := time.Now()

			code, err := runPodman(ctx, cfg, PodmanRun{}, podmanPlan{
				args: func(string, podmanFiles, *Session) ([][]string, error) {
					return [][]string{{"run"}}, nil
				},
				termGrace: termGrace,
				killGrace: tc.killGrace,
			})
			if err != nil || code != tc.wantCode {
				t.Errorf("runPodman = %d, %v; want %d, nil", code, err, tc.wantCode)
			}

			if took := time.Since(start); took < termGrace {
				t.Errorf("runPodman returned after %s, before the grace period", took)
			}

			addr, ok := <-servedAfterCancel
			if !ok {
				t.Error("the server did not serve while podman ran after ctx ended")
			} else {
				assertRefused(t, addr)
			}

			if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
				t.Errorf("directories of registries.conf after runPodman: %v", dirs)
			}

			if tc.wantSignal != "" {
				if got := fakeRecord(t, out, "signal"); got != tc.wantSignal {
					t.Errorf("signals of podman = %q, want %q", got, tc.wantSignal)
				}
			}
		})
	}
}
