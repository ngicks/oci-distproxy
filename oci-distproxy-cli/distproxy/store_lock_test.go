//go:build linux || darwin

package distproxy

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLockStoreDirSharedTogether(t *testing.T) {
	dir := t.TempDir()

	first, err := lockStoreDir(testDeadline(t), dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	second, err := lockStoreDir(testDeadline(t), dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := probeStoreLock(t, dir, syscall.LOCK_EX); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("exclusive probe beside two shared locks = %v, want EWOULDBLOCK", err)
	}

	for _, release := range []func() error{first, second} {
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}

	if err := probeStoreLock(t, dir, syscall.LOCK_EX); err != nil {
		t.Errorf("exclusive probe after release = %v", err)
	}

	assertEmptyDir(t, dir)
}

func TestLockStoreDirWaitsForHolder(t *testing.T) {
	for _, tc := range []struct {
		name              string
		held              int
		waiterIsExclusive bool
	}{
		{"writer waits for writer", syscall.LOCK_EX, true},
		{"writer waits for reader", syscall.LOCK_SH, true},
		{"reader waits for writer", syscall.LOCK_EX, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			holder := holdStoreLock(t, dir, tc.held)
			stderr := newNoteWriter()

			type result struct {
				release func() error
				err     error
			}

			done := make(chan result, 1)

			go func() {
				release, err := lockStoreDir(testDeadline(t), dir, tc.waiterIsExclusive, stderr)
				done <- result{release, err}
			}()

			<-stderr.written

			if err := holder.Close(); err != nil {
				t.Fatal(err)
			}

			res := <-done
			if res.err != nil {
				t.Fatal(res.err)
			}

			if err := res.release(); err != nil {
				t.Fatal(err)
			}

			if got := stderr.String(); strings.Count(got, "note: ") != 1 ||
				!strings.Contains(got, dir) {
				t.Errorf("stderr = %q, want one note that names %s", got, dir)
			}

			assertEmptyDir(t, dir)
		})
	}
}

func TestLockStoreDirCancel(t *testing.T) {
	dir := t.TempDir()
	holdStoreLock(t, dir, syscall.LOCK_EX)

	ctx, cancel := context.WithCancelCause(testDeadline(t))
	defer cancel(nil)

	stderr := newNoteWriter()
	done := make(chan error, 1)

	go func() {
		_, err := lockStoreDir(ctx, dir, true, stderr)
		done <- err
	}()

	<-stderr.written

	cause := errors.New("interrupted")
	cancel(cause)

	// main maps an error of context.Canceled to the bare signal and loses
	// the exit code of the command, so the wait reports the cause instead.
	if err := <-done; !errors.Is(err, cause) || errors.Is(err, context.Canceled) ||
		!strings.Contains(err.Error(), dir) {
		t.Errorf("lockStoreDir after cancel = %v, want the cause %v naming %s", err, cause, dir)
	}
}

func TestLockStoreDirMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")

	if _, err := lockStoreDir(t.Context(), dir, false, nil); !errors.Is(err, os.ErrNotExist) ||
		!strings.Contains(err.Error(), dir) {
		t.Errorf("lockStoreDir of a missing directory = %v, want ErrNotExist naming %s", err, dir)
	}
}

func TestSessionHoldsStoreLock(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readOnly bool
		// conflict is the probe the session refuses, and fine the probe it
		// allows.
		conflict, fine int
	}{
		{"writable", false, syscall.LOCK_SH, 0},
		{"read-only", true, syscall.LOCK_EX, syscall.LOCK_SH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			cfg := DefaultConfig()
			cfg.Store.Dir = dir

			sess, err := StartSession(t.Context(), cfg, SessionOption{
				ReadOnly: tc.readOnly, NoListen: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			if err := probeStoreLock(t, dir, tc.conflict); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Errorf("probe beside the session = %v, want EWOULDBLOCK", err)
			}

			if tc.fine != 0 {
				if err := probeStoreLock(t, dir, tc.fine); err != nil {
					t.Errorf("probe beside the session = %v, want the lock", err)
				}
			}

			if err := sess.Close(); err != nil {
				t.Fatal(err)
			}

			if err := probeStoreLock(t, dir, syscall.LOCK_EX); err != nil {
				t.Errorf("exclusive probe after Close = %v", err)
			}

			assertEmptyDir(t, dir)
		})
	}
}

func TestSessionsOfOneProcessShareReadOnlyStore(t *testing.T) {
	dir := t.TempDir()

	cfg := DefaultConfig()
	cfg.Store.Dir = dir

	// The read-only sessions of two copy sources, or of a pull beside a
	// verify, may read one directory at once.
	for range 2 {
		sess, err := StartSession(
			testDeadline(t),
			cfg,
			SessionOption{ReadOnly: true, NoListen: true},
		)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = sess.Close() })
	}
}

func TestStoreReadOnlyMissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")

	cfg := DefaultConfig()
	cfg.Store.Dir = dir

	_, err := StartSession(t.Context(), cfg, SessionOption{ReadOnly: true, NoListen: true})
	if err == nil || !strings.Contains(err.Error(), "open store directory") ||
		strings.Contains(err.Error(), "lock") {
		t.Errorf("read-only session of a missing directory = %v, want the error of the open", err)
	}

	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("read-only session created %s: %v", dir, err)
	}
}

// TestWrapperCancelWhileStoreLocked ends ctx while each wrapper waits for
// the lock of its store directory. Each wrapper starts a session that serves
// past the end of ctx, and the wait must still end with ctx.
func TestWrapperCancelWhileStoreLocked(t *testing.T) {
	const image = "docker.io/example/app:v1"

	for _, tc := range []struct {
		name string
		// setup prepares the wrapper on the store directory dir and returns
		// the function that runs it.
		setup func(t *testing.T, dir string) wrapperRun
		// held is the lock that keeps the wrapper waiting.
		held int
	}{
		{"podman push", func(t *testing.T, dir string) wrapperRun {
			cfg := DefaultConfig()
			cfg.Store.Dir = dir
			cfg.Podman.Bin, _ = fakePodman(t)

			return func(ctx context.Context, stderr io.Writer) (int, error) {
				return PodmanPush(ctx, cfg, PodmanPushRun{Image: image, Stderr: stderr})
			}
		}, syscall.LOCK_SH},
		{"gpg verify", func(t *testing.T, dir string) wrapperRun {
			cfg := DefaultConfig()
			cfg.Store.Dir = dir
			cfg.Skopeo.Bin, _ = fakeSkopeo(t)
			cfg.Gpg.Verify.Fingerprints = []string{gpgTestKey}

			return func(ctx context.Context, stderr io.Writer) (int, error) {
				return GpgVerify(ctx, cfg, GpgRun{Refs: []string{image}, Stderr: stderr})
			}
		}, syscall.LOCK_EX},
		{"oras discover", func(t *testing.T, dir string) wrapperRun {
			cfg := DefaultConfig()
			cfg.Store.Dir = dir
			cfg.Oras.Bin, _ = fakeOras(t)

			return func(ctx context.Context, stderr io.Writer) (int, error) {
				return OrasRunCommand(ctx, cfg, OrasRun{
					Command: []string{"discover"}, Args: []string{image}, Stderr: stderr,
				})
			}
		}, syscall.LOCK_EX},
		{"skopeo copy source", func(t *testing.T, dir string) wrapperRun {
			cfg := DefaultConfig()
			cfg.Copy.Src = StoreConfig{Dir: dir, Layout: "registry"}
			cfg.Copy.DestRemote = true
			cfg.Skopeo.Bin, _ = fakeSkopeo(t)

			return func(ctx context.Context, stderr io.Writer) (int, error) {
				return SkopeoCopy(ctx, cfg, SkopeoCopyRun{Refs: []string{image}, Stderr: stderr})
			}
		}, syscall.LOCK_EX},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTempDir(t)

			dir := t.TempDir()
			holdStoreLock(t, dir, tc.held)

			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)

			stderr := newNoteWriter()
			cause := errors.New("interrupted")

			go func() {
				<-stderr.written
				cancel(cause)
			}()

			type result struct {
				code int
				err  error
			}

			done := make(chan result, 1)

			run := tc.setup(t, dir)

			go func() {
				code, err := run(ctx, stderr)
				done <- result{code, err}
			}()

			select {
			case res := <-done:
				if !errors.Is(res.err, cause) || res.code != 0 {
					t.Errorf("%s after cancel = %d, %v; want the cause %v",
						tc.name, res.code, res.err, cause)
				}
			case <-testDeadline(t).Done():
				t.Fatalf("%s still waits for the lock after the end of ctx", tc.name)
			}

			if !strings.Contains(stderr.String(), "note: ") {
				t.Errorf("stderr = %q, want the note about the lock", stderr.String())
			}
		})
	}
}

// wrapperRun runs a wrapper with ctx and stderr.
type wrapperRun func(ctx context.Context, stderr io.Writer) (int, error)

func TestPruneReleasesStoreLock(t *testing.T) {
	stderr := newNoteWriter()

	for _, tc := range []struct {
		name   string
		layout string
		plant  func(t *testing.T, dir string)
	}{
		{"pruned", "flat", nil},
		{"refused layout", "modified-oci", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "refset.json"), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.plant != nil {
				tc.plant(t, dir)
			}

			_, err := Prune(t.Context(), StoreConfig{Dir: dir, Layout: tc.layout}, true, stderr)
			if (err != nil) != (tc.plant != nil) {
				t.Errorf("Prune = %v", err)
			}

			if err := probeStoreLock(t, dir, syscall.LOCK_EX); err != nil {
				t.Errorf("exclusive probe after Prune = %v", err)
			}
		})
	}

	if got := stderr.String(); got != "" {
		t.Errorf("stderr = %q, want no note", got)
	}
}

// holdStoreLock takes the flock how on a descriptor of dir of its own,
// which conflicts with lockStoreDir as the lock of another process does.
// The cleanup closes the descriptor.
func holdStoreLock(t *testing.T, dir string, how int) *os.File {
	t.Helper()

	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = f.Close() })

	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	return f
}

// probeStoreLock reports the error of taking the flock how on a new
// descriptor of dir right now. The descriptor is closed before it returns.
func probeStoreLock(t *testing.T, dir string, how int) error {
	t.Helper()

	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = f.Close() }()

	return syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
}
