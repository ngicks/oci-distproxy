package distproxy

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
)

func TestOrasCopyArgs(t *testing.T) {
	bin, _ := fakeOras(t)
	src, _ := gpgStore(t)
	destDir := filepath.Join(t.TempDir(), "dest")

	sessionOpts := func(prefix string) []string {
		return []string{prefix + "plain-http", prefix + "distribution-spec", "v1.1-referrers-api"}
	}

	for _, tc := range []struct {
		name    string
		cfg     func(c *Config)
		refs    []string
		options []string
		// head is what precedes the two refs; src and dest are the refs,
		// each a suffix when the side is a store.
		head      []string
		src, dest []string
	}{
		{
			name:    "store to store",
			refs:    []string{gpgPortRef, "docker.io/busybox@" + testDigest},
			options: []string{"--concurrency", "2", "-d"},
			head: slices.Concat(
				[]string{"cp", "-r"}, sessionOpts("--from-"), sessionOpts("--to-"),
				[]string{"--concurrency", "2", "-d"},
			),
			src:  []string{"/" + gpgPortRepo + ":v1", "/docker.io/library/busybox@" + testDigest},
			dest: []string{"/" + gpgPortRepo + ":v1", "/docker.io/library/busybox@" + testDigest},
		},
		{
			name: "remote source by tag and digest",
			cfg: func(c *Config) {
				c.Copy.Src, c.Copy.SrcRemote = StoreConfig{}, true
			},
			refs:    []string{"docker.io/busybox:1.37.0@" + testDigest},
			options: []string{"--from-plain-http", "--from-username=u", "-r"},
			head: slices.Concat(
				[]string{"cp", "-r"}, sessionOpts("--to-"),
				[]string{"--from-plain-http", "--from-username=u", "-r"},
			),
			src:  []string{"docker.io/library/busybox@" + testDigest},
			dest: []string{"/docker.io/library/busybox:1.37.0"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "record")
			t.Setenv("FAKE_ORAS_OUT", out)

			cfg := orasCopyTestConfig(src, StoreConfig{Dir: destDir, Layout: "flat"}, bin)
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}

			stderr := runOrasCopy(t, cfg, OrasCopyRun{Refs: tc.refs, Options: tc.options}, 0)
			if !strings.Contains(stderr, "oras cp: "+strconv.Itoa(len(tc.refs))+" of "+
				strconv.Itoa(len(tc.refs))+" images copied, 0 failed") {
				t.Errorf("stderr:\n%s\nwant the summary", stderr)
			}

			for i := range tc.refs {
				argv := fakeArgvOf(t, out, "argv."+strconv.Itoa(i+1))
				if len(argv) != len(tc.head)+2 || !slices.Equal(argv[:len(tc.head)], tc.head) ||
					!matchOrasRef(argv[len(tc.head)], tc.src[i]) ||
					!matchOrasRef(argv[len(tc.head)+1], tc.dest[i]) {
					t.Errorf("argv %d = %q, want %q then %s and %s", i+1, argv, tc.head,
						tc.src[i], tc.dest[i])
				}
			}
		})
	}
}

// matchOrasRef reports whether got is want, or the address of a session
// followed by want when want starts with /.
func matchOrasRef(got, want string) bool {
	if !strings.HasPrefix(want, "/") {
		return got == want
	}

	addr, ok := strings.CutSuffix(got, want)

	return ok && strings.HasPrefix(addr, "127.0.0.1:") && !strings.Contains(addr, "/")
}

func TestOrasCopyRefused(t *testing.T) {
	bin, out := fakeOras(t)
	src, _ := gpgStore(t)
	good := []string{gpgPortRef}

	remoteSrc := func(c *Config) { c.Copy.Src, c.Copy.SrcRemote = StoreConfig{}, true }

	for _, tc := range []struct {
		name    string
		cfg     func(c *Config)
		refs    []string
		options []string
		want    string
	}{
		{
			name: "ref without tag and digest",
			refs: []string{"docker.io/library/busybox", gpgPortRef, "registry.corp:5000/team/x"},
			want: `image ref "docker.io/library/busybox" has no tag and no digest: ` +
				"give a tag or a digest",
		},
		{name: "no ref", want: "no image ref"},
		{name: "short name", refs: []string{"busybox:1.37.0"}, want: "has no registry host"},
		{
			name: "both remote",
			cfg: func(c *Config) {
				remoteSrc(c)
				c.Copy.Dest, c.Copy.DestRemote = StoreConfig{}, true
			},
			refs: good, want: "--src-remote and --dest-remote are both set",
		},
		{
			name: "tar destination",
			cfg:  func(c *Config) { c.Copy.Dest = StoreConfig{Tar: "/x.tar", Layout: "flat"} },
			refs: good, want: `destination: tar store "/x.tar" is read-only`,
		},
		{
			name: "read-only",
			cfg:  func(c *Config) { c.Serve.ReadOnly = true },
			refs: good, want: "serve.read_only is set",
		},
		{
			name: "unknown option", refs: good, options: []string{"--bogus"},
			want: `unknown option "--bogus"`,
		},
		{
			name: "argument after --", refs: good, options: []string{"--force", "docker.io/x/y:v1"},
			want: `the options after -- take no argument, and "docker.io/x/y:v1" is one`,
		},
		{
			name: "plain http of a store destination", refs: good,
			options: []string{"--to-plain-http"},
			want:    "option --to-plain-http is refused: the destination is a store",
		},
		{
			name: "credentials of a store source", refs: good,
			options: []string{"--from-username", "u"},
			want:    "option --from-username is refused: the source is a store",
		},
		{
			name: "distribution spec of a store source", refs: good,
			options: []string{"--from-distribution-spec=v1.1-referrers-tag"},
			want:    "option --from-distribution-spec is refused: the source is a store",
		},
		{
			name: "oci layout of a remote source", cfg: remoteSrc, refs: good,
			options: []string{"--from-oci-layout"},
			want:    "option --from-oci-layout is refused",
		},
		{
			name: "resolve of a remote source", cfg: remoteSrc, refs: good,
			options: []string{"--from-resolve", "a:1:b"},
			want:    "option --from-resolve is refused",
		},
		{
			name: "resolve", refs: good, options: []string{"--resolve=a:1:b"},
			want: "option --resolve is refused",
		},
		{
			name: "no recursion", refs: good, options: []string{"--recursive=false"},
			want: "option --recursive=false is refused: oras cp always copies referrers",
		},
		{
			name: "no recursion by shorthand", refs: good, options: []string{"-dr=0"},
			want: "option --recursive=0 is refused",
		},
		{
			name: "missing oras", refs: good,
			cfg:  func(c *Config) { c.Oras.Bin = filepath.Join(t.TempDir(), "absent") },
			want: "oras: oras executable",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := orasCopyTestConfig(
				src, StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}, bin,
			)
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}

			code, err := OrasCopy(t.Context(), cfg, OrasCopyRun{Refs: tc.refs, Options: tc.options})
			if err == nil || code != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("OrasCopy = %d, %v; want an error containing %q", code, err, tc.want)
			}

			if n := fakeCalls(t, out); n != 0 {
				t.Errorf("oras ran %d times, want none", n)
			}
		})
	}
}

// TestOrasCopyReport lets the fake oras fail for one of three refs from a
// refs file.
func TestOrasCopyReport(t *testing.T) {
	bin, out := fakeOras(t)
	src, _ := gpgStore(t)
	t.Setenv("FAKE_ORAS_FAIL", "team/bad")

	refsFile := filepath.Join(t.TempDir(), "refs.txt")
	if err := os.WriteFile(refsFile, []byte(
		"# images\n\nregistry.corp:5000/team/bad:v1\ndocker.io/library/busybox:1.37.0\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := orasCopyTestConfig(
		src, StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}, bin,
	)

	stderr := runOrasCopy(t, cfg, OrasCopyRun{Refs: []string{gpgPortRef}, RefsFile: refsFile}, 1)

	for _, want := range []string{
		"copy 2/3 registry.corp:5000/team/bad:v1",
		"oras cp: failed: registry.corp:5000/team/bad:v1: oras exited with 1",
		"oras cp: 2 of 3 images copied, 1 failed",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	if n := fakeCalls(t, out); n != 3 {
		t.Errorf("oras ran %d times, want 3", n)
	}
}

// TestOrasCopySessionWrites starts a blob upload on both sessions while the
// fake oras runs. The source store gets 405, and the destination store, the
// control, gets 202.
func TestOrasCopySessionWrites(t *testing.T) {
	bin, out := fakeOras(t)
	holdOras(t, out)

	src := StoreConfig{Dir: t.TempDir(), Layout: "registry"}
	cfg := orasCopyTestConfig(src, StoreConfig{Dir: t.TempDir(), Layout: "registry"}, bin)

	var (
		g    errgroup.Group
		code int
	)

	g.Go(func() error {
		var err error

		code, err = OrasCopy(t.Context(), cfg, OrasCopyRun{
			Refs: []string{"docker.io/library/busybox:1.37.0"}, Stderr: &lockedBuffer{},
		})

		return err
	})

	waitOrasStarted(t, out)

	addrs := orasSessionAddrs(t, out, 1)
	if len(addrs) != 2 {
		t.Fatalf("session addresses = %q, want the source and the destination", addrs)
	}

	if got := uploadStatus(t, addrs[0]); got != http.StatusMethodNotAllowed {
		t.Errorf("POST upload to the source: status %d, want 405", got)
	}

	if got := uploadStatus(t, addrs[1]); got != http.StatusAccepted {
		t.Errorf("POST upload to the destination: status %d, want 202", got)
	}

	releaseOras(t, out)

	if err := g.Wait(); err != nil || code != 0 {
		t.Errorf("OrasCopy = %d, %v; want 0, nil", code, err)
	}
}

// TestOrasCopyRefsStdin reads refs from a RefsFile of "-" after Refs.
func TestOrasCopyRefsStdin(t *testing.T) {
	bin, out := fakeOras(t)
	src, _ := gpgStore(t)

	cfg := orasCopyTestConfig(
		src, StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}, bin,
	)

	stderr := runOrasCopy(t, cfg, OrasCopyRun{
		Refs:     []string{gpgPortRef},
		RefsFile: "-",
		Stdin:    strings.NewReader("# more\n\ndocker.io/library/busybox:1.37.0\n"),
	}, 0)

	if !strings.Contains(stderr, "copy 2/2 docker.io/library/busybox:1.37.0\n") {
		t.Errorf("stderr:\n%s\nwant the ref of stdin second", stderr)
	}

	if n := fakeCalls(t, out); n != 2 {
		t.Fatalf("oras ran %d times, want 2", n)
	}

	if argv := fakeArgvOf(t, out, "argv.2"); !matchOrasRef(
		argv[len(argv)-2], "/docker.io/library/busybox:1.37.0",
	) {
		t.Errorf("argv 2 = %q, want the ref of stdin as the source", argv)
	}
}

// TestOrasCopyCancel ends ctx while the first of two refs copies, and checks
// that oras gets SIGTERM after the grace, that the second ref does not start
// and that nothing outlives the run.
func TestOrasCopyCancel(t *testing.T) {
	bin, out := fakeOras(t)
	t.Setenv("FAKE_ORAS_SLEEP", "30")
	src, _ := gpgStore(t)

	cfg := orasCopyTestConfig(
		src, StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}, bin,
	)

	stderr := &lockedBuffer{}
	start := time.Now()

	code, err := orasCopy(cancelWhenStarted(t, out), cfg, OrasCopyRun{
		Refs:   []string{gpgPortRef, "docker.io/library/busybox:1.37.0"},
		Stderr: stderr,
	}, orasPlan{termGrace: 50 * time.Millisecond, killGrace: time.Second})

	if !errors.Is(err, context.Canceled) || code != 0 {
		t.Errorf("orasCopy = %d, %v; want context.Canceled", code, err)
	}

	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("orasCopy took %s, want the end after the grace", took)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("oras ran %d times, want 1", n)
	}

	for _, want := range []string{
		"oras cp: failed: " + gpgPortRef + ": oras exited with 143", "1 not started",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	assertSessionsClosed(t, orasSessionAddrs(t, out, 1))
	assertOrasGone(t, out)
}

// TestOrasCopyCancelBetweenRefs ends ctx when the first of two refs starts.
// oras finishes that ref within the grace, as after an interrupt that oras
// handles, and the second ref does not start.
func TestOrasCopyCancelBetweenRefs(t *testing.T) {
	bin, out := fakeOras(t)
	src, _ := gpgStore(t)

	cfg := orasCopyTestConfig(
		src, StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"}, bin,
	)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	stderr := &cancelingBuffer{on: "copy 1/2 ", cancel: cancel}

	code, err := orasCopy(ctx, cfg, OrasCopyRun{
		Refs:   []string{gpgPortRef, "docker.io/library/busybox:1.37.0"},
		Stderr: stderr,
	}, orasPlan{termGrace: time.Minute})

	if !errors.Is(err, context.Canceled) || code != 0 {
		t.Errorf("orasCopy = %d, %v; want context.Canceled", code, err)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("oras ran %d times, want 1", n)
	}

	if want := "oras cp: 1 of 2 images copied, 0 failed, 1 not started"; !strings.Contains(
		stderr.String(), want,
	) {
		t.Errorf("stderr:\n%s\nwant %q", stderr, want)
	}

	assertSessionsClosed(t, orasSessionAddrs(t, out, 1))
}

// TestOrasCopyCancelBeforeStart ends ctx before the first copy and checks
// that no server starts.
func TestOrasCopyCancelBeforeStart(t *testing.T) {
	setup := func(t *testing.T) (cfg Config, destDir, out string) {
		bin, out := fakeOras(t)

		destDir = filepath.Join(t.TempDir(), "dest")
		cfg = orasCopyTestConfig(StoreConfig{}, StoreConfig{Dir: destDir, Layout: "flat"}, bin)
		cfg.Copy.SrcRemote = true

		return cfg, destDir, out
	}

	assertNothingRan := func(t *testing.T, code int, err error, destDir, out string) {
		t.Helper()

		if !errors.Is(err, context.Canceled) || code != 0 {
			t.Errorf("OrasCopy = %d, %v; want context.Canceled", code, err)
		}

		if _, err := os.Stat(destDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("destination directory: %v, want it absent", err)
		}

		if n := fakeCalls(t, out); n != 0 {
			t.Errorf("oras ran %d times", n)
		}
	}

	t.Run("stdin that never ends", func(t *testing.T) {
		cfg, destDir, out := setup(t)

		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() {
			_ = w.Close()
			_ = r.Close()
		})

		if _, err := w.WriteString("docker.io/library/busybox:1.37.0\n"); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)

		// Closing the write end ends a read that ctx failed to end, so a
		// failing test does not hang.
		watchdog := time.AfterFunc(10*time.Second, func() {
			t.Error("OrasCopy still reads stdin 10s after ctx ended")

			_ = w.Close()
		})
		defer watchdog.Stop()

		code, err := OrasCopy(ctx, cfg, OrasCopyRun{RefsFile: "-", Stdin: r})
		assertNothingRan(t, code, err, destDir, out)
	})

	t.Run("after the refs", func(t *testing.T) {
		cfg, destDir, out := setup(t)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		code, err := OrasCopy(
			ctx,
			cfg,
			OrasCopyRun{Refs: []string{"docker.io/library/busybox:1.37.0"}},
		)
		assertNothingRan(t, code, err, destDir, out)
	})
}

// cancelingBuffer is a lockedBuffer that calls cancel once a write holds on.
type cancelingBuffer struct {
	lockedBuffer

	on     string
	cancel context.CancelFunc
}

func (b *cancelingBuffer) Write(p []byte) (int, error) {
	if strings.Contains(string(p), b.on) {
		b.cancel()
	}

	return b.lockedBuffer.Write(p)
}

func orasCopyTestConfig(src, dest StoreConfig, bin string) Config {
	cfg := DefaultConfig()
	cfg.Copy.Src, cfg.Copy.Dest = src, dest
	cfg.Oras.Bin = bin

	return cfg
}

// runOrasCopy runs OrasCopy and fails unless it returns wantCode and no
// error. It returns the stderr of the run.
func runOrasCopy(t *testing.T, cfg Config, run OrasCopyRun, wantCode int) string {
	t.Helper()

	stderr := &lockedBuffer{}
	run.Stderr = stderr

	code, err := OrasCopy(t.Context(), cfg, run)
	if err != nil || code != wantCode {
		t.Fatalf("OrasCopy = %d, %v; want %d; stderr:\n%s", code, err, wantCode, stderr)
	}

	return stderr.String()
}
