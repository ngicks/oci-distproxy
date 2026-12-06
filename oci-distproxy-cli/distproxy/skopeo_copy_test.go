package distproxy

import (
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
	"testing"
	"time"

	ocidigest "github.com/opencontainers/go-digest"
)

func TestSkopeoCopyRefused(t *testing.T) {
	bin, out := fakeSkopeo(t)

	dir := func(name string) StoreConfig {
		return StoreConfig{Dir: filepath.Join(t.TempDir(), name), Layout: "registry"}
	}
	good := []string{"docker.io/library/busybox:latest"}

	for _, tc := range []struct {
		name string
		cfg  func(c *Config)
		run  SkopeoCopyRun
		want []string
	}{
		{
			name: "both remote",
			cfg: func(c *Config) {
				c.Copy.Src, c.Copy.SrcRemote, c.Copy.DestRemote = StoreConfig{}, true, true
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"--src-remote and --dest-remote are both set"},
		},
		{
			name: "remote with a location",
			cfg:  func(c *Config) { c.Copy.SrcRemote = true },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"the source is remote", "--src-dir="},
		},
		{
			name: "neither",
			cfg:  func(c *Config) { c.Copy.Dest = StoreConfig{Layout: "registry"} },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"no destination", "--dest-dir", "--dest-remote"},
		},
		{
			name: "invalid store",
			cfg:  func(c *Config) { c.Copy.Src.Layout = "bogus" },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"source store", `unknown store layout "bogus"`},
		},
		{
			name: "tar destination",
			cfg:  func(c *Config) { c.Copy.Dest = StoreConfig{Tar: "/x.tar", Layout: "flat"} },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{`tar store "/x.tar" is read-only`, "destination"},
		},
		{
			name: "url destination without write",
			cfg: func(c *Config) {
				c.Copy.Dest = StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"}
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"--dest-url-write"},
		},
		{
			name: "read-only",
			cfg:  func(c *Config) { c.Serve.ReadOnly = true },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"serve.read_only"},
		},
		{
			name: "same directory",
			cfg: func(c *Config) {
				wd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}

				rel, err := filepath.Rel(wd, c.Copy.Src.Dir)
				if err != nil {
					t.Fatal(err)
				}

				c.Copy.Dest.Dir = rel + "/"
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"the same store"},
		},
		{
			name: "same url",
			cfg: func(c *Config) {
				c.Copy.Src = StoreConfig{Url: "http://u:secret@127.0.0.1:9/s", Layout: "flat"}
				c.Copy.Dest = StoreConfig{
					Url: "http://u:secret@127.0.0.1:9/s/", UrlWrite: true, Layout: "flat",
				}
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"the same store", "http://127.0.0.1:9/s"},
		},
		{
			name: "same bucket",
			cfg: func(c *Config) {
				c.Copy.Src = StoreConfig{S3: S3Config{Bucket: "b", Prefix: "p/"}, Layout: "flat"}
				c.Copy.Dest = StoreConfig{S3: S3Config{Bucket: "b", Prefix: "/p"}, Layout: "flat"}
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"the same store", "--src-s3-bucket=b"},
		},
		{
			name: "all from remote",
			cfg:  func(c *Config) { c.Copy.Src, c.Copy.SrcRemote = StoreConfig{}, true },
			run:  SkopeoCopyRun{All: true},
			want: []string{"--all needs a source store"},
		},
		{
			name: "all from registry layout",
			run:  SkopeoCopyRun{All: true},
			want: []string{`--all needs the source store layout "flat" or "modified-oci"`},
		},
		{
			name: "all with refs",
			cfg:  func(c *Config) { c.Copy.Src.Layout = "flat" },
			run:  SkopeoCopyRun{All: true, Refs: good},
			want: []string{"--all takes no image ref"},
		},
		{
			name: "no ref",
			want: []string{"no image ref"},
		},
		{
			name: "unparsable refs",
			run: SkopeoCopyRun{
				Refs: []string{"ubuntu", good[0], "docker://docker.io/x:1", "[::1]:5000/a:1"},
			},
			want: []string{
				`"ubuntu" has no registry host`, "has a transport prefix", "IPv6",
			},
		},
		{
			name: "missing refs file",
			run:  SkopeoCopyRun{RefsFile: filepath.Join(t.TempDir(), "absent")},
			want: []string{"--refs-file", "absent"},
		},
		{
			name: "no skopeo",
			cfg:  func(c *Config) { c.Skopeo.Bin = filepath.Join(t.TempDir(), "absent") },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"skopeo: skopeo executable", "--skopeo-bin"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := skopeoTestConfig(dir("src"), dir("dest"))
			cfg.Skopeo.Bin = bin

			if tc.cfg != nil {
				tc.cfg(&cfg)
			}

			code, err := SkopeoCopy(t.Context(), cfg, tc.run)
			if err == nil || code != 0 {
				t.Fatalf("SkopeoCopy = %d, %v; want a refusal", code, err)
			}

			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q in it", err, want)
				}
			}

			if strings.Contains(err.Error(), "secret") {
				t.Errorf("err = %v, shows the password of the url", err)
			}

			for _, d := range []string{cfg.Copy.Src.Dir, cfg.Copy.Dest.Dir} {
				if _, err := os.Stat(d); d != "" && err == nil {
					t.Errorf("store directory %s exists after a refusal", d)
				}
			}

			if n := fakeCalls(t, out); n != 0 {
				t.Errorf("skopeo ran %d times", n)
			}
		})
	}
}

func TestSkopeoCopyArgs(t *testing.T) {
	store := func(name, addr string) copySide {
		ap, err := net.ResolveTCPAddr("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}

		return copySide{name: name, flag: map[string]string{
			sourceSide: "src", destinationSide: "dest",
		}[name], sess: &Session{addr: ap}}
	}
	remote := func(name string) copySide {
		s := store(name, "127.0.0.1:1")
		s.remote, s.sess = true, nil

		return s
	}

	const d = "sha256:0000000000000000000000000000000000000000000000000000000000000001"

	head := []string{"copy", "--all", "--preserve-digests"}

	for _, tc := range []struct {
		name      string
		src, dest copySide
		ref       string
		options   []string
		want      []string
	}{
		{
			name: "store to store",
			src:  store(sourceSide, "127.0.0.1:1001"),
			dest: store(destinationSide, "127.0.0.1:1002"),
			ref:  "registry.corp:5000/team/app:v1",
			want: []string{
				"--src-tls-verify=false", "--dest-tls-verify=false",
				"docker://127.0.0.1:1001/registry.corp_5000/team/app:v1",
				"docker://127.0.0.1:1002/registry.corp_5000/team/app:v1",
			},
		},
		{
			name:    "store to remote",
			src:     store(sourceSide, "127.0.0.1:1001"),
			dest:    remote(destinationSide),
			ref:     "registry.corp:5000/team/app@" + d,
			options: []string{"--dest-creds", "u:p"},
			want: []string{
				"--src-tls-verify=false", "--dest-creds", "u:p",
				"docker://127.0.0.1:1001/registry.corp_5000/team/app@" + d,
				"docker://registry.corp:5000/team/app@" + d,
			},
		},
		{
			name:    "remote to store",
			src:     remote(sourceSide),
			dest:    store(destinationSide, "127.0.0.1:1002"),
			ref:     "docker.io/ubuntu",
			options: []string{"--src-tls-verify=false"},
			want: []string{
				"--dest-tls-verify=false", "--src-tls-verify=false",
				"docker://docker.io/library/ubuntu:latest",
				"docker://127.0.0.1:1002/docker.io/library/ubuntu:latest",
			},
		},
		{
			name:    "tls option of the user wins",
			src:     store(sourceSide, "127.0.0.1:1001"),
			dest:    store(destinationSide, "127.0.0.1:1002"),
			ref:     "docker.io/library/ubuntu:24.04@" + d,
			options: []string{"--src-tls-verify", "--dest-tls-verify=true"},
			want: []string{
				"--src-tls-verify", "--dest-tls-verify=true",
				"docker://127.0.0.1:1001/docker.io/library/ubuntu@" + d,
				"docker://127.0.0.1:1002/docker.io/library/ubuntu:24.04",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseImageRef(tc.ref)
			if err != nil {
				t.Fatal(err)
			}

			img := newCopyImage(r)

			got := copyArgs(
				head,
				tc.src,
				tc.dest,
				tc.options,
				tc.src.imageAddr(img),
				tc.dest.imageAddr(img),
			)
			if want := slices.Concat(head, tc.want); !slices.Equal(got, want) {
				t.Errorf("argv = %q, want %q", got, want)
			}
		})
	}

	t.Run("referrer", func(t *testing.T) {
		r, err := parseImageRef("registry.corp:5000/team/app:v1")
		if err != nil {
			t.Fatal(err)
		}

		img := newCopyImage(r)
		src, dest := store(sourceSide, "127.0.0.1:1001"), remote(destinationSide)

		got := []string{src.digestAddr(img, d), dest.digestAddr(img, d)}
		want := []string{
			"docker://127.0.0.1:1001/registry.corp_5000/team/app@" + d,
			"docker://registry.corp:5000/team/app@" + d,
		}

		if !slices.Equal(got, want) {
			t.Errorf("referrer addresses = %q, want %q", got, want)
		}
	})
}

func TestSkopeoCopyRefsFile(t *testing.T) {
	text := "# images\n\ndocker.io/library/a:1\n  ghcr.io/b/c:2  \n\t# indented comment\n"

	file := filepath.Join(t.TempDir(), "refs.txt")
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}

	want := []string{"docker.io/library/a:1", "ghcr.io/b/c:2"}

	got, err := readRefsFile(file, nil)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("readRefsFile(file) = %q, %v; want %q", got, err, want)
	}

	got, err = readRefsFile("-", strings.NewReader(text))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("readRefsFile(-) = %q, %v; want %q", got, err, want)
	}

	if _, err := readRefsFile("-", nil); err == nil {
		t.Error("readRefsFile(-) without stdin: no error")
	}
}

// TestSkopeoCopyReport runs a fake skopeo that fails for one ref, and checks
// the report, the exit code, and that the options reach every run, the
// copies of referrers included.
func TestSkopeoCopyReport(t *testing.T) {
	bin, out := fakeSkopeo(t)

	tmp := t.TempDir()
	src := StoreConfig{Dir: filepath.Join(tmp, "src"), Layout: "registry"}
	img := seedSkopeoImage(t, src, testRepo, "multi")

	cfg := skopeoTestConfig(src, StoreConfig{Dir: filepath.Join(tmp, "dest"), Layout: "flat"})
	cfg.Skopeo.Bin = bin

	t.Setenv("FAKE_SKOPEO_FAIL", "/bad/")

	stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{
		Refs:     []string{testRepo + ":multi", "docker.io/bad/one:v1"},
		RefsFile: "-",
		Stdin:    strings.NewReader("# more\ndocker.io/bad/two:v1\n"),
		Options:  []string{"--retry-times", "3"},
	}, 1)

	for _, want := range []string{
		"copy 1/3 " + testRepo + ":multi\n",
		"copy 2/3 docker.io/bad/one:v1\n",
		"copy 3/3 docker.io/bad/two:v1\n",
		"  referrer 3/3 ",
		"skopeo copy: failed: docker.io/bad/one:v1: skopeo exited with 3\n",
		"skopeo copy: failed: docker.io/bad/two:v1: skopeo exited with 3\n",
		"skopeo copy: 1 of 3 images copied, 2 failed\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	// One image, three referrers and two failed images.
	if n := fakeCalls(t, out); n != 6 {
		t.Fatalf("skopeo ran %d times, want 6", n)
	}

	referrers := map[ocidigest.Digest]bool{}

	for i := 1; i <= 6; i++ {
		argv := fakeArgvOf(t, out, "argv."+strconv.Itoa(i))
		if !slices.Contains(argv, "--retry-times") || argv[0] != "copy" {
			t.Errorf("run %d: argv = %q, want copy with the options", i, argv)
		}

		if from, ok := strings.CutPrefix(
			argv[len(argv)-2],
			"docker://",
		); ok &&
			strings.Contains(from, "@") {
			referrers[ocidigest.Digest(from[strings.Index(from, "@")+1:])] = true
		}
	}

	for _, m := range [][]byte{img.ofIndex, img.ofOfIndex, img.ofPlatform} {
		if !referrers[ocidigest.Digest(digest(m))] {
			t.Errorf("referrer %s was not copied; copied %v", digest(m), referrers)
		}
	}
}

// TestSkopeoCopyAllSkips copies every tag of a flat store that also holds a
// repository without a registry host, which --all skips with a warning.
func TestSkopeoCopyAllSkips(t *testing.T) {
	bin, out := fakeSkopeo(t)

	src := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "flat"}

	sess := startTestSession(t, storeOnly(src), SessionOption{})
	for _, repo := range []string{testRepo, "library/plain"} {
		if resp, body := pushImage(
			t,
			"http://"+sess.Addr(),
			repo,
			"v1",
		); resp.StatusCode != http.StatusCreated {
			t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
		}
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := skopeoTestConfig(
		src,
		StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"},
	)
	cfg.Skopeo.Bin = bin

	stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{All: true}, 0)

	for _, want := range []string{
		`warning: skopeo copy: skip repository "library/plain"`,
		"copy 1/1 " + testRepo + ":v1\n",
		"1 of 1 images copied, 0 failed",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("skopeo ran %d times, want 1", n)
	}
}

// TestSkopeoCopyCancel ends ctx while the first of two refs copies, and
// checks that skopeo gets SIGTERM after the grace and that the second ref
// does not start.
func TestSkopeoCopyCancel(t *testing.T) {
	bin, out := fakeSkopeo(t)
	t.Setenv("FAKE_SKOPEO_SLEEP", "30")

	cfg := skopeoTestConfig(
		StoreConfig{},
		StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"},
	)
	cfg.Copy.SrcRemote = true
	cfg.Skopeo.Bin = bin

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() {
		for {
			if _, err := os.Stat(out + ".started"); err == nil {
				cancel()
				return
			}

			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()

	stderr := &lockedBuffer{}
	start := time.Now()

	code, err := skopeoCopy(ctx, cfg, SkopeoCopyRun{
		Refs:   []string{"docker.io/library/a:1", "docker.io/library/b:1"},
		Stderr: stderr,
	}, skopeoPlan{termGrace: 50 * time.Millisecond, killGrace: time.Second})

	if !errors.Is(err, context.Canceled) || code != 0 {
		t.Errorf("skopeoCopy = %d, %v; want context.Canceled", code, err)
	}

	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("skopeoCopy took %s, want the end after the grace", took)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("skopeo ran %d times, want 1", n)
	}

	for _, want := range []string{
		"failed: docker.io/library/a:1: skopeo exited with 143", "1 not started",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}
}

// fakeSkopeoScript counts its calls in $FAKE_SKOPEO_OUT.count and keeps the
// arguments of call n in $FAKE_SKOPEO_OUT.argv.<n>. It exits 3 when an
// argument contains $FAKE_SKOPEO_FAIL. With $FAKE_SKOPEO_SLEEP it creates
// $FAKE_SKOPEO_OUT.started and the sleep replaces it.
const fakeSkopeoScript = `#!/bin/sh
out="$FAKE_SKOPEO_OUT"
n=$(( $(cat "$out.count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$out.count"
printf '%s\0' "$@" > "$out.argv.$n"
if [ -n "$FAKE_SKOPEO_FAIL" ]; then
  for a in "$@"; do
    case "$a" in *"$FAKE_SKOPEO_FAIL"*) exit 3 ;; esac
  done
fi
if [ -n "$FAKE_SKOPEO_SLEEP" ]; then
  : > "$out.started"
  exec sleep "$FAKE_SKOPEO_SLEEP"
fi
exit 0
`

// fakeSkopeo writes the fake skopeo into a new directory and points
// FAKE_SKOPEO_OUT at a file prefix next to it.
func fakeSkopeo(t *testing.T) (bin, out string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the fake skopeo is a shell script")
	}

	dir := t.TempDir()
	bin = filepath.Join(dir, "skopeo")

	if err := os.WriteFile(bin, []byte(fakeSkopeoScript), 0o755); err != nil {
		t.Fatal(err)
	}

	out = filepath.Join(dir, "record")
	t.Setenv("FAKE_SKOPEO_OUT", out)

	return bin, out
}
