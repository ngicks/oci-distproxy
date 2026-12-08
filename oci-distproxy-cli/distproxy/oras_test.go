package distproxy

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
)

func TestOrasRunCommandArgs(t *testing.T) {
	bin, out := fakeOras(t)
	store := StoreConfig{Dir: filepath.Join(t.TempDir(), "store"), Layout: "flat"}

	cfg := storeOnly(store)
	cfg.Oras.Bin = bin

	code, err := OrasRunCommand(t.Context(), cfg, OrasRun{
		Command: []string{"tag"},
		Args:    []string{"registry.corp:5000/team/app:v1", "v2", "-v3"},
		Options: []string{"--concurrency", "2", "--plain-http=false"},
	})
	if err != nil || code != 0 {
		t.Fatalf("OrasRunCommand = %d, %v; want 0, nil", code, err)
	}

	argv := fakeArgvOf(t, out, "argv.1")
	head := []string{"tag", "--concurrency", "2", "--plain-http=false", "--plain-http", "--"}

	if len(argv) != len(head)+3 || !slices.Equal(argv[:len(head)], head) ||
		!strings.HasPrefix(argv[len(head)], "127.0.0.1:") ||
		!strings.HasSuffix(argv[len(head)], "/registry.corp_5000/team/app:v1") ||
		!slices.Equal(argv[len(head)+1:], []string{"v2", "-v3"}) {
		t.Errorf("argv = %q, want %q <session>/registry.corp_5000/team/app:v1 v2 -v3",
			argv, head)
	}
}

func TestOrasRunCommandExitCode(t *testing.T) {
	bin, _ := fakeOras(t)
	t.Setenv("FAKE_ORAS_EXIT", "3")

	cfg := storeOnly(StoreConfig{Dir: filepath.Join(t.TempDir(), "store")})
	cfg.Oras.Bin = bin

	var stdout bytes.Buffer

	code, err := OrasRunCommand(t.Context(), cfg, OrasRun{
		Command: []string{"push"},
		Args:    []string{"docker.io/team/app:v1", "f.txt"},
		Stdout:  &stdout,
	})
	if err != nil || code != 3 {
		t.Fatalf("OrasRunCommand = %d, %v; want 3, nil", code, err)
	}

	if stdout.String() != "fake oras output\n" {
		t.Errorf("stdout = %q, want the output of oras", stdout.String())
	}
}

// TestOrasRunCommandReadOnlyServe runs a read command on a store that
// serve.read_only marks read-only.
func TestOrasRunCommandReadOnlyServe(t *testing.T) {
	bin, out := fakeOras(t)
	store, _ := gpgStore(t)

	cfg := storeOnly(store)
	cfg.Oras.Bin = bin
	cfg.Serve.ReadOnly = true

	code, err := OrasRunCommand(t.Context(), cfg, OrasRun{
		Command: []string{"manifest", "fetch"},
		Args:    []string{gpgPortRef},
	})
	if err != nil || code != 0 {
		t.Fatalf("OrasRunCommand = %d, %v; want 0, nil", code, err)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("oras ran %d times, want 1", n)
	}
}

func TestOrasRunCommandRefused(t *testing.T) {
	bin, out := fakeOras(t)
	dir := StoreConfig{Dir: filepath.Join(t.TempDir(), "store"), Layout: "registry"}
	ref := "docker.io/library/busybox:1.37.0"

	writes := []OrasRun{
		{Command: []string{"attach"}, Args: []string{ref, "f.txt"}},
		{Command: []string{"push"}, Args: []string{ref, "f.txt"}},
		{Command: []string{"tag"}, Args: []string{ref, "v2"}},
		{Command: []string{"manifest", "push"}, Args: []string{ref, "m.json"}},
	}

	type refusal struct {
		name  string
		store StoreConfig
		cfg   func(c *Config)
		run   OrasRun
		want  string
	}

	cases := []refusal{
		{
			name: "no ref", store: dir,
			run:  OrasRun{Command: []string{"discover"}, Options: []string{ref}},
			want: "oras discover: no image ref",
		},
		{
			name: "no store", store: StoreConfig{Layout: "registry"},
			run:  OrasRun{Command: []string{"discover"}, Args: []string{ref}},
			want: "oras discover: no store",
		},
		{
			name: "missing oras", store: dir,
			cfg:  func(c *Config) { c.Oras.Bin = filepath.Join(t.TempDir(), "absent") },
			run:  OrasRun{Command: []string{"resolve"}, Args: []string{ref}},
			want: "oras: oras executable",
		},
	}

	for _, w := range writes {
		name := strings.Join(w.Command, " ")
		cases = append(cases,
			refusal{
				name: name + " with serve.read_only", store: dir,
				cfg: func(c *Config) { c.Serve.ReadOnly = true },
				run: w,
				want: "oras " + name + ": serve.read_only is set: oras " + name +
					" needs a store that takes writes",
			},
			refusal{
				name: name + " on a tar store", store: StoreConfig{Tar: "/x.tar", Layout: "flat"},
				run:  w,
				want: `oras ` + name + `: tar store "/x.tar" is read-only`,
			},
			refusal{
				name:  name + " on a url store",
				store: StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"},
				run:   w,
				want:  "a url store without --url-write is read-only: set --url-write to write to it",
			},
		)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := storeOnly(tc.store)
			cfg.Oras.Bin = bin

			if tc.cfg != nil {
				tc.cfg(&cfg)
			}

			code, err := OrasRunCommand(t.Context(), cfg, tc.run)
			if err == nil || code != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("OrasRunCommand = %d, %v; want an error containing %q", code, err, tc.want)
			}

			if n := fakeCalls(t, out); n != 0 {
				t.Errorf("oras ran %d times, want none", n)
			}
		})
	}
}

// TestOrasRunCommandSessionWrites starts a blob upload on the session while
// the fake oras runs. The read commands get 405 from a store that takes
// writes, and push, the control, gets 202.
func TestOrasRunCommandSessionWrites(t *testing.T) {
	ref := "docker.io/library/busybox:1.37.0"

	for _, tc := range []struct {
		command    []string
		args       []string
		wantStatus int
	}{
		{[]string{"discover"}, []string{ref}, http.StatusMethodNotAllowed},
		{[]string{"resolve"}, []string{ref}, http.StatusMethodNotAllowed},
		{[]string{"pull"}, []string{ref}, http.StatusMethodNotAllowed},
		{[]string{"manifest", "fetch"}, []string{ref}, http.StatusMethodNotAllowed},
		{[]string{"push"}, []string{ref, "f.txt"}, http.StatusAccepted},
	} {
		t.Run(strings.Join(tc.command, " "), func(t *testing.T) {
			bin, out := fakeOras(t)
			holdOras(t, out)

			cfg := storeOnly(StoreConfig{Dir: t.TempDir(), Layout: "registry"})
			cfg.Oras.Bin = bin

			var (
				g    errgroup.Group
				code int
			)

			g.Go(func() error {
				var err error

				code, err = OrasRunCommand(t.Context(), cfg, OrasRun{
					Command: tc.command, Args: tc.args,
				})

				return err
			})

			waitOrasStarted(t, out)

			addrs := orasSessionAddrs(t, out, 1)
			if len(addrs) != 1 {
				t.Fatalf("session addresses = %q, want one", addrs)
			}

			if got := uploadStatus(t, addrs[0]); got != tc.wantStatus {
				t.Errorf("POST upload: status %d, want %d", got, tc.wantStatus)
			}

			releaseOras(t, out)

			if err := g.Wait(); err != nil || code != 0 {
				t.Errorf("OrasRunCommand = %d, %v; want 0, nil", code, err)
			}
		})
	}
}

// TestOrasRunCommandCancel ends ctx before the session starts and while oras
// runs.
func TestOrasRunCommandCancel(t *testing.T) {
	t.Run("before start", func(t *testing.T) {
		bin, out := fakeOras(t)

		storeDir := filepath.Join(t.TempDir(), "store")
		cfg := storeOnly(StoreConfig{Dir: storeDir, Layout: "flat"})
		cfg.Oras.Bin = bin

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		code, err := OrasRunCommand(ctx, cfg, OrasRun{
			Command: []string{"push"}, Args: []string{"docker.io/team/app:v1", "f.txt"},
		})
		if !errors.Is(err, context.Canceled) || code != 0 {
			t.Errorf("OrasRunCommand = %d, %v; want context.Canceled", code, err)
		}

		// A writable session creates its directory store on start.
		if _, err := os.Stat(storeDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("store directory: %v, want it absent", err)
		}

		if n := fakeCalls(t, out); n != 0 {
			t.Errorf("oras ran %d times, want none", n)
		}
	})

	t.Run("while oras runs", func(t *testing.T) {
		bin, out := fakeOras(t)
		t.Setenv("FAKE_ORAS_SLEEP", "30")

		cfg := storeOnly(StoreConfig{Dir: t.TempDir(), Layout: "registry"})
		cfg.Oras.Bin = bin

		start := time.Now()

		code, err := orasRunCommand(cancelWhenStarted(t, out), cfg, OrasRun{
			Command: []string{"discover"}, Args: []string{"docker.io/library/busybox:1.37.0"},
		}, orasPlan{termGrace: 50 * time.Millisecond, killGrace: time.Second})

		// SIGTERM ended the fake oras, and the exit code reports it.
		if err != nil || code != 128+int(syscall.SIGTERM) {
			t.Errorf("orasRunCommand = %d, %v; want %d, nil", code, err, 128+int(syscall.SIGTERM))
		}

		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("orasRunCommand took %s, want the end after the grace", took)
		}

		assertSessionsClosed(t, orasSessionAddrs(t, out, 1))
		assertOrasGone(t, out)
	})
}

// fakeOrasScript counts its calls in $FAKE_ORAS_OUT.count, keeps the
// arguments of call n in $FAKE_ORAS_OUT.argv.<n>, prints one line and exits
// with $FAKE_ORAS_EXIT. It fails the call when an argument contains
// $FAKE_ORAS_FAIL. With $FAKE_ORAS_SLEEP it writes its pid to
// $FAKE_ORAS_OUT.pid, creates $FAKE_ORAS_OUT.started and the sleep replaces
// it. With $FAKE_ORAS_HOLD it creates $FAKE_ORAS_OUT.started and waits until
// $FAKE_ORAS_OUT.release exists.
const fakeOrasScript = `#!/bin/sh
out="$FAKE_ORAS_OUT"
n=$(( $(cat "$out.count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$out.count"
printf '%s\0' "$@" > "$out.argv.$n"
if [ -n "$FAKE_ORAS_FAIL" ]; then
  for a in "$@"; do
    case "$a" in *"$FAKE_ORAS_FAIL"*) echo "Error: fake failure" >&2; exit 1 ;; esac
  done
fi
if [ -n "$FAKE_ORAS_SLEEP" ]; then
  echo "$$" > "$out.pid"
  : > "$out.started"
  exec sleep "$FAKE_ORAS_SLEEP"
fi
if [ -n "$FAKE_ORAS_HOLD" ]; then
  : > "$out.started"
  while [ ! -e "$out.release" ]; do sleep 0.05; done
fi
echo "fake oras output"
exit "${FAKE_ORAS_EXIT:-0}"
`

// fakeOras writes the fake oras into a new directory and points
// FAKE_ORAS_OUT at a file prefix next to it.
func fakeOras(t *testing.T) (bin, out string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the fake oras is a shell script")
	}

	dir := t.TempDir()
	bin = filepath.Join(dir, "oras")

	if err := os.WriteFile(bin, []byte(fakeOrasScript), 0o755); err != nil {
		t.Fatal(err)
	}

	out = filepath.Join(dir, "record")
	t.Setenv("FAKE_ORAS_OUT", out)

	return bin, out
}

// holdOras makes the fake oras that records to out wait for releaseOras. A
// test that fails before releaseOras releases it on cleanup.
func holdOras(t *testing.T, out string) {
	t.Helper()

	t.Setenv("FAKE_ORAS_HOLD", "1")
	t.Cleanup(func() { _ = os.WriteFile(out+".release", nil, 0o644) })
}

// releaseOras lets the fake oras of holdOras exit.
func releaseOras(t *testing.T, out string) {
	t.Helper()

	if err := os.WriteFile(out+".release", nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// waitOrasStarted waits until the fake oras that records to out runs with
// $FAKE_ORAS_SLEEP or $FAKE_ORAS_HOLD.
func waitOrasStarted(t *testing.T, out string) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(out + ".started"); err == nil {
			return
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatal("the fake oras did not start within 10s")
}

// orasSessionAddrs returns the session addresses in the arguments of call n
// of the fake oras, in their order.
func orasSessionAddrs(t *testing.T, out string, n int) []string {
	t.Helper()

	var addrs []string

	for _, arg := range fakeArgvOf(t, out, "argv."+strconv.Itoa(n)) {
		if addr, _, ok := strings.Cut(arg, "/"); ok && strings.HasPrefix(addr, "127.0.0.1:") {
			addrs = append(addrs, addr)
		}
	}

	return addrs
}

// uploadStatus starts a blob upload on the session at addr and returns the
// status of the answer.
func uploadStatus(t *testing.T, addr string) int {
	t.Helper()

	resp, _ := send(t, http.MethodPost, "http://"+addr+"/v2/"+testRepo+"/blobs/uploads/", "", nil)

	return resp.StatusCode
}

// assertSessionsClosed fails unless no server listens on any of addrs.
func assertSessionsClosed(t *testing.T, addrs []string) {
	t.Helper()

	if len(addrs) == 0 {
		t.Fatal("no session address to check")
	}

	for _, addr := range addrs {
		if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = conn.Close()

			t.Errorf("session %s still listens", addr)
		}
	}
}

// assertOrasGone fails unless the process of the fake oras that recorded its
// pid to out no longer exists.
func assertOrasGone(t *testing.T, out string) {
	t.Helper()

	b, err := os.ReadFile(out + ".pid")
	if err != nil {
		t.Fatal(err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}

	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("signal 0 to oras %d = %v, want %v", pid, err, syscall.ESRCH)
	}
}
