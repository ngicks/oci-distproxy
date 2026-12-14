//go:build linux || darwin

package distproxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/fakessh"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

func TestSshStoreReadsAndWritesTheFarDirectory(t *testing.T) {
	f := newFakeSsh(t)
	far := filepath.Join(t.TempDir(), "far")

	cfg := f.config("fake-host:" + far)

	s, err := openStore(t.Context(), cfg.Store, f.remote, false, "", io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	// Larger than one SFTP write, so that a blob travels in many requests.
	blob := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)

	w, err := s.inner.Writer(ctx, "/a/blob", false)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Write(blob); err != nil {
		t.Fatal(err)
	}

	if err := w.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// PutContent renames over an existing file.
	for _, content := range []string{"first", "second"} {
		if err := s.inner.PutContent(ctx, "/a/b/small", []byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.inner.GetContent(ctx, "/a/b/small")
	if err != nil || string(got) != "second" {
		t.Errorf("GetContent = %q, %v; want second", got, err)
	}

	r, err := s.inner.Reader(ctx, "/a/blob", 5)
	if err != nil {
		t.Fatal(err)
	}

	read, err := io.ReadAll(r)
	_ = r.Close()

	if err != nil || !bytes.Equal(read, blob[5:]) {
		t.Errorf("Reader at 5 read %d bytes, %v; want the %d bytes of the blob after 5",
			len(read), err, len(blob)-5)
	}

	if err := s.close(false); err != nil {
		t.Fatal(err)
	}

	onDisk, err := os.ReadFile(filepath.Join(far, "a", "blob"))
	if err != nil || !bytes.Equal(onDisk, blob) {
		t.Errorf("far blob holds %d bytes, %v; want %d", len(onDisk), err, len(blob))
	}

	f.assertGone(t, 2)
}

// TestSshStoreModesFollowTheUmask checks that a file and a directory created
// over SFTP get the modes of the umask of the far side, 027 in the fake ssh,
// and not 0666 and 0777.
func TestSshStoreModesFollowTheUmask(t *testing.T) {
	f := newFakeSsh(t)
	far := t.TempDir()

	s, err := openStore(
		t.Context(),
		f.config("fake-host:"+far).Store,
		f.remote,
		false,
		"",
		io.Discard,
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.inner.PutContent(t.Context(), "/dir/file", []byte("x")); err != nil {
		t.Fatal(err)
	}

	if err := s.close(false); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]fs.FileMode{
		"dir":      fs.ModeDir | 0o750,
		"dir/file": 0o640,
	} {
		info, err := os.Stat(filepath.Join(far, name))
		if err != nil {
			t.Fatal(err)
		}

		if info.Mode() != want {
			t.Errorf("mode of %s = %v, want %v", name, info.Mode(), want)
		}
	}
}

func TestSshStoreStagedStoreOfTheFarNode(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME names the user cache directory on Linux only")
	}

	f := newFakeSsh(t)

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	s, err := openStore(t.Context(), f.config("fake-host").Store, f.remote, false, "", io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.inner.PutContent(t.Context(), "/x", []byte("x")); err != nil {
		t.Fatal(err)
	}

	if err := s.close(false); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(cache, stagedStorePath, "x")); err != nil {
		t.Errorf("staged store of the far node: %v", err)
	}

	cfg := f.config("fake-host")
	cfg.Store.Layout = string(exportlayout.Flat)

	_, err = openStore(t.Context(), cfg.Store, f.remote, false, "", io.Discard)
	if err == nil ||
		!strings.Contains(err.Error(), "name a store directory with --ssh fake-host:<dir>") {
		t.Errorf("staged far store with the flat layout = %v, want a refusal", err)
	}
}

func TestSshStoreHoldsTheFarLock(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readOnly bool
		// conflict is the probe the store refuses, and fine the probe it
		// allows.
		conflict, fine int
	}{
		{"writable", false, syscall.LOCK_SH, 0},
		{"read-only", true, syscall.LOCK_EX, syscall.LOCK_SH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSsh(t)
			far := t.TempDir()

			s, err := openStore(
				t.Context(),
				f.config("fake-host:"+far).Store,
				f.remote,
				tc.readOnly,
				"",
				io.Discard,
			)
			if err != nil {
				t.Fatal(err)
			}

			if err := probeStoreLock(t, far, tc.conflict); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Errorf("probe beside the store = %v, want EWOULDBLOCK", err)
			}

			if tc.fine != 0 {
				if err := probeStoreLock(t, far, tc.fine); err != nil {
					t.Errorf("probe beside the store = %v, want the lock", err)
				}
			}

			if tc.readOnly {
				if err := s.inner.PutContent(t.Context(), "/x", []byte("x")); err == nil {
					t.Error("PutContent on a read-only ssh store succeeded")
				}
			}

			if err := s.close(false); err != nil {
				t.Fatal(err)
			}

			if err := probeStoreLock(t, far, syscall.LOCK_EX); err != nil {
				t.Errorf("exclusive probe after close = %v", err)
			}

			f.assertGone(t, 2)
		})
	}
}

func TestSshStoreMissingFarBinary(t *testing.T) {
	f := newFakeSsh(t)
	f.remote.farBin = filepath.Join(t.TempDir(), "absent", "oci-distproxy")

	var stderr lockedBuffer

	_, err := openStore(
		t.Context(), f.config("fake-host:"+t.TempDir()).Store, f.remote, false, "", &stderr,
	)
	if err == nil || !strings.Contains(err.Error(), "has no executable oci-distproxy") ||
		!strings.Contains(err.Error(), f.remote.farBin) {
		t.Errorf("open with a missing far binary = %v, want an error naming it", err)
	}

	f.assertGone(t, 1)
}

func TestSshStoreMissingSftpSubsystem(t *testing.T) {
	f := newFakeSsh(t)
	t.Setenv(fakessh.EnvNoSftp, "1")

	far := t.TempDir()

	var stderr lockedBuffer

	_, err := openStore(t.Context(), f.config("fake-host:"+far).Store, f.remote, false, "", &stderr)
	if err == nil || !strings.Contains(err.Error(), "SFTP subsystem") {
		t.Errorf("open without an SFTP subsystem = %v, want an error naming it", err)
	}

	if !strings.Contains(stderr.String(), "subsystem request failed") {
		t.Errorf("stderr = %q, want the message of ssh", stderr.String())
	}

	f.assertGone(t, 2)

	if err := probeStoreLock(t, far, syscall.LOCK_EX); err != nil {
		t.Errorf("exclusive probe after the failed open = %v", err)
	}
}

func TestSshStoreMissingSsh(t *testing.T) {
	f := newFakeSsh(t)
	f.remote.bin = filepath.Join(t.TempDir(), "absent-ssh")

	_, err := openStore(t.Context(), f.config("fake-host").Store, f.remote, false, "", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "ssh executable") ||
		!strings.Contains(err.Error(), "ssh.bin") {
		t.Errorf("open with a missing ssh = %v, want an error naming ssh.bin", err)
	}
}

// TestSshStoreInterruptedHold ends ctx while the far store hold waits for
// the lock of the far directory.
func TestSshStoreInterruptedHold(t *testing.T) {
	f := newFakeSsh(t)
	far := t.TempDir()
	holdStoreLock(t, far, syscall.LOCK_EX)

	stderr := newNoteWriter()

	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("interrupted by the test")

	opened := make(chan error, 1)

	go func() {
		s, err := openStore(ctx, f.config("fake-host:"+far).Store, f.remote, false, "", stderr)
		if err == nil {
			_ = s.close(false)
		}

		opened <- err
	}()

	<-stderr.written
	cancel(cause)

	if err := <-opened; !errors.Is(err, cause) {
		t.Errorf("interrupted open = %v, want the cause of ctx", err)
	}

	if !strings.Contains(stderr.String(), "waiting for it") {
		t.Errorf("stderr = %q, want the note of the far wait", stderr.String())
	}

	f.assertGone(t, 1)
}

// TestSshStoreInterruptedSftp ends ctx while the SFTP session does not
// answer.
func TestSshStoreInterruptedSftp(t *testing.T) {
	f := newFakeSsh(t)
	far := t.TempDir()

	ready := filepath.Join(t.TempDir(), "sftp-ready")
	t.Setenv(fakessh.EnvSftpHang, ready)

	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("interrupted by the test")

	opened := make(chan error, 1)

	go func() {
		s, err := openStore(ctx, f.config("fake-host:"+far).Store, f.remote, false, "", io.Discard)
		if err == nil {
			_ = s.close(false)
		}

		opened <- err
	}()

	if !waitForFile(ready) {
		t.Fatal("the SFTP session did not start")
	}

	cancel(cause)

	if err := <-opened; !errors.Is(err, cause) {
		t.Errorf("interrupted open = %v, want the cause of ctx", err)
	}

	f.assertGone(t, 2)

	if err := probeStoreLock(t, far, syscall.LOCK_EX); err != nil {
		t.Errorf("exclusive probe after the interrupted open = %v", err)
	}
}

func TestParseSshLocation(t *testing.T) {
	for _, tc := range []struct {
		loc, host, dir, err string
	}{
		{loc: "host", host: "host"},
		{loc: "user@host:/srv/store", host: "user@host", dir: "/srv/store"},
		{loc: "host:rel/store:x", host: "host", dir: "rel/store:x"},
		{loc: ":/srv", err: "names no host"},
		{loc: "-oProxyCommand=x:/srv", err: "which ssh would read as an option"},
		{loc: "host:", err: "the directory after the colon is empty"},
		{loc: "[::1]:/srv/store", err: "Host alias in ~/.ssh/config"},
		{loc: "[fe80::1%eth0]", err: "Host alias in ~/.ssh/config"},
	} {
		host, dir, err := parseSshLocation(tc.loc, "src-")

		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) ||
				!strings.Contains(err.Error(), "--src-ssh") {
				t.Errorf("parseSshLocation(%q) = %v, want %q", tc.loc, err, tc.err)
			}
		case err != nil || host != tc.host || dir != tc.dir:
			t.Errorf("parseSshLocation(%q) = %q, %q, %v; want %q, %q",
				tc.loc, host, dir, err, tc.host, tc.dir)
		}
	}
}

func TestShellQuote(t *testing.T) {
	got := shellQuote([]string{"/opt/far bin's/oci-distproxy", "store", "--dir=$HOME"})
	want := `'/opt/far bin'\''s/oci-distproxy' 'store' '--dir=$HOME'`

	if got != want {
		t.Errorf("shellQuote = %s, want %s", got, want)
	}
}

// TestSshStoreFarDirReachesFarNodeUnchanged names a far dir full of shell
// syntax that starts with -. It is relative, so it lies below the working
// directory of the far command, which the fake ssh shares with the test.
func TestSshStoreFarDirReachesFarNodeUnchanged(t *testing.T) {
	f := newFakeSsh(t)
	wd := t.TempDir()
	t.Chdir(wd)

	dir := "-far dir $HOME; `touch pwned` 'q'"

	s, err := openStore(
		t.Context(),
		f.config("fake-host:"+dir).Store,
		f.remote,
		false,
		"",
		io.Discard,
	)
	if err != nil {
		t.Fatal(err)
	}

	if want := `store directory "` + filepath.Join(wd, dir) + `" on fake-host`; s.location != want {
		t.Errorf("location = %s, want %s", s.location, want)
	}

	if err := s.close(false); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(wd)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 || entries[0].Name() != dir || !entries[0].IsDir() {
		t.Errorf("working directory of the far node holds %v, want only the directory %q",
			entries, dir)
	}

	f.assertGone(t, 2)
}

func TestParseHoldLine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		line    string
		readErr error
		want    string
	}{
		{"empty", "", io.EOF, "no store hold line"},
		{"not json", "usage: oci-distproxy\n", nil, "is no store hold line"},
		{"relative dir", `{"version":"v1","dir":"store"}` + "\n", nil, "names no absolute directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseHoldLine([]byte(tc.line), tc.readErr)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("parseHoldLine(%q) = %v, want %q", tc.line, err, tc.want)
			}
		})
	}

	dir, err := parseHoldLine([]byte(`{"version":"v1","dir":"/srv/store"}`+"\n"), nil)
	if err != nil || dir != "/srv/store" {
		t.Errorf("parseHoldLine of a good line = %q, %v; want /srv/store", dir, err)
	}
}

func TestFarHoldError(t *testing.T) {
	lineErr := errors.New("no store hold line: EOF")

	for _, tc := range []struct {
		name   string
		end    childEnd
		stderr string
		want   []string
	}{
		{
			"far binary missing", childEnd{code: 127}, "",
			[]string{"has no executable oci-distproxy", "/far/oci-distproxy", "exit status 127"},
		},
		{
			"far binary not executable", childEnd{code: 126}, "",
			[]string{"has no executable oci-distproxy", "exit status 126"},
		},
		{"ssh failure", childEnd{code: 255}, "", []string{"ssh failed with exit status 255"}},
		{"other status", childEnd{code: 125}, "error: lock", []string{"exited with status 125"}},
		{
			"exit 0 without a line", childEnd{}, "",
			[]string{"too old for this command", "/far/oci-distproxy", "--remote-bin"},
		},
		{
			"unknown flag", childEnd{code: 125}, "error: unknown flag: --store-flags-only\n",
			[]string{"too old for this command", "--remote-bin"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := farHoldError(
				"store hold on h",
				"h",
				"/far/oci-distproxy",
				tc.end,
				tc.stderr,
				lineErr,
			)

			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("farHoldError = %v, want %q", err, want)
				}
			}
		})
	}
}

// TestSshStoreOldFarBinary runs a far oci-distproxy that knows neither
// --store-flags-only nor store hold.
func TestSshStoreOldFarBinary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script string
	}{
		{"unknown flag", "echo 'error: unknown flag: --store-flags-only' >&2\nexit 125\n"},
		{"unknown command", "echo 'oci-distproxy is a registry'\nexit 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSsh(t)
			f.remote.farBin = filepath.Join(t.TempDir(), "old-oci-distproxy")

			if err := os.WriteFile(
				f.remote.farBin,
				[]byte("#!/bin/sh\n"+tc.script),
				0o755,
			); err != nil {
				t.Fatal(err)
			}

			_, err := openStore(
				t.Context(),
				f.config("fake-host:"+t.TempDir()).Store,
				f.remote,
				false,
				"",
				io.Discard,
			)
			if err == nil || !strings.Contains(err.Error(), "too old for this command") ||
				!strings.Contains(err.Error(), f.remote.farBin) {
				t.Errorf("open with an old far binary = %v, want an error naming it too old", err)
			}

			f.assertGone(t, 1)
		})
	}
}

// TestSshStoreCloseAfterSftpDeath kills the SFTP session of an open store
// under a fake ssh that behaves like sshd. close reports the dead session,
// unless the run was interrupted.
func TestSshStoreCloseAfterSftpDeath(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted %v", interrupted), func(t *testing.T) {
			f := newFakeSsh(t)
			sftpPids := filepath.Join(t.TempDir(), "sftp-pids")
			t.Setenv(fakessh.EnvSshd, "1")
			t.Setenv(fakessh.EnvSftpPids, sftpPids)

			far := t.TempDir()

			s, err := openStore(
				t.Context(),
				f.config("fake-host:"+far).Store,
				f.remote,
				false,
				"",
				io.Discard,
			)
			if err != nil {
				t.Fatal(err)
			}

			b, err := os.ReadFile(sftpPids)
			if err != nil {
				t.Fatal(err)
			}

			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}

			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}

			err = s.close(interrupted)

			switch {
			case interrupted && err != nil:
				t.Errorf("close after an interrupt = %v, want nil", err)
			case !interrupted && (err == nil || !strings.Contains(err.Error(), "sftp session")):
				t.Errorf("close after the death of the SFTP session = %v, want its error", err)
			}

			f.assertGone(t, 2)

			if err := probeStoreLock(t, far, syscall.LOCK_EX); err != nil {
				t.Errorf("exclusive probe after close = %v", err)
			}
		})
	}
}
