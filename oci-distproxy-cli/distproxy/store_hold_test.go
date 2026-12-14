package distproxy

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreHold(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	done := make(chan error, 1)

	go func() {
		err := StoreHold(testDeadline(t), cfg, StoreHoldRun{Stdin: stdinR, Stdout: stdoutW})
		_ = stdoutW.Close()

		done <- err
	}()

	want, err := json.Marshal(StoreHoldLine{Version: Version(), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}

	line := make([]byte, len(want)+1)
	if _, err := io.ReadFull(stdoutR, line); err != nil {
		t.Fatal(err)
	}

	if string(line) != string(want)+"\n" {
		t.Errorf("stdout line = %q, want %q", line, string(want)+"\n")
	}

	if err := stdinW.Close(); err != nil {
		t.Fatal(err)
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if rest, err := io.ReadAll(stdoutR); err != nil || len(rest) != 0 {
		t.Errorf("stdout after the line = %q, %v; want nothing", rest, err)
	}

	assertEmptyDir(t, dir)
}

func TestStoreHoldEndsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(testDeadline(t))
	defer cancel()

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()

	stdinR, stdinW := io.Pipe()
	defer func() { _ = stdinW.Close() }()

	stdout := newNoteWriter()
	done := make(chan error, 1)

	go func() {
		done <- StoreHold(ctx, cfg, StoreHoldRun{Stdin: stdinR, Stdout: stdout})
	}()

	<-stdout.written
	cancel()

	if err := <-done; err != nil {
		t.Errorf("StoreHold after cancel = %v, want nil", err)
	}
}

// TestStoreHoldEofEndsLockWait closes stdin while StoreHold waits for the
// lock, as the end of an ssh connection does on the far node.
func TestStoreHoldEofEndsLockWait(t *testing.T) {
	ctx := testDeadline(t)
	dir := t.TempDir()

	release, err := lockStoreDir(ctx, dir, true, nil)
	if err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = dir

	stdinR, stdinW := io.Pipe()
	stderr := newNoteWriter()

	var stdout strings.Builder

	done := make(chan error, 1)

	go func() {
		done <- StoreHold(ctx, cfg, StoreHoldRun{Stdin: stdinR, Stdout: &stdout, Stderr: stderr})
	}()

	<-stderr.written

	if err := stdinW.Close(); err != nil {
		t.Fatal(err)
	}

	if err := <-done; !errors.Is(err, errStdinEof) {
		t.Errorf("StoreHold after the EOF of stdin = %v, want %v", err, errStdinEof)
	}

	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no line", stdout.String())
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}

	again, err := lockStoreDir(ctx, dir, true, failWriter{t})
	if err != nil {
		t.Fatal(err)
	}

	_ = again()
}

// failWriter fails the test on any write, such as a note about a lock wait.
type failWriter struct{ t *testing.T }

func (w failWriter) Write(p []byte) (int, error) {
	w.t.Errorf("unexpected write %q", p)
	return len(p), nil
}

func TestStoreHoldStagedStore(t *testing.T) {
	cache := t.TempDir()
	userCacheDir := func() (string, error) { return cache, nil }
	staged := filepath.Join(cache, "oci-distproxy", "store")

	err := StoreHold(t.Context(), DefaultConfig(), StoreHoldRun{
		ReadOnly: true, Stdin: strings.NewReader(""), Stdout: io.Discard,
		UserCacheDir: userCacheDir,
	})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), staged) {
		t.Errorf("read-only StoreHold of a missing staged store = %v, want ErrNotExist naming %s",
			err, staged)
	}

	var stdout strings.Builder

	if err := StoreHold(t.Context(), DefaultConfig(), StoreHoldRun{
		Stdin: strings.NewReader(""), Stdout: &stdout, UserCacheDir: userCacheDir,
	}); err != nil {
		t.Fatal(err)
	}

	var line StoreHoldLine
	if err := json.Unmarshal([]byte(stdout.String()), &line); err != nil || line.Dir != staged {
		t.Errorf("stdout = %q, %v; want the directory %s", stdout.String(), err, staged)
	}

	assertStagedStoreMode(t, cache)
}

func TestStoreHoldRefused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store StoreConfig
		want  string
	}{
		{
			"tar", StoreConfig{Tar: "/x.tar", Layout: "flat"},
			"--tar is set: store hold takes a store directory",
		},
		{
			"url", StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"},
			"--url is set: store hold takes a store directory",
		},
		{
			"s3", StoreConfig{S3: S3Config{Bucket: "b"}, Layout: "flat"},
			"--s3-bucket is set: store hold takes a store directory",
		},
		{
			"ssh", StoreConfig{Ssh: "host:/srv/store", Layout: "registry"},
			"--ssh is set: store hold takes a store directory",
		},
		{"two", StoreConfig{Dir: "/d", Tar: "/x.tar", Layout: "flat"}, "--dir and --tar are set"},
		{"staged with flat", StoreConfig{Layout: "flat"}, "name a store with --dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store = tc.store

			var stdout strings.Builder

			err := StoreHold(t.Context(), cfg, StoreHoldRun{
				Stdin: strings.NewReader(""), Stdout: &stdout,
				UserCacheDir: func() (string, error) { return t.TempDir(), nil },
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("StoreHold = %v, want an error with %q", err, tc.want)
			}

			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
		})
	}
}
