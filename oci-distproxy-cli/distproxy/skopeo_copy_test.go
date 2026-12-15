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
	good := []string{"docker.io/library/busybox:1.37.0"}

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
			name: "two source locations",
			cfg:  func(c *Config) { c.Copy.Src.Tar = "/x.tar" },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{
				"source store: --src-dir and --src-tar are set: " +
					"set only one of --src-dir, --src-tar, --src-url, --src-s3-bucket and --src-ssh",
			},
		},
		{
			name: "two destination locations",
			cfg:  func(c *Config) { c.Copy.Dest.Tar = "/x.tar" },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{
				"destination store: --dest-dir and --dest-tar are set: " +
					"set only one of --dest-dir, --dest-tar, --dest-url, --dest-s3-bucket and --dest-ssh",
			},
		},
		{
			name: "destination url write without url",
			cfg:  func(c *Config) { c.Copy.Dest.UrlWrite = true },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"destination store: --dest-url-write is set without --dest-url"},
		},
		{
			name: "tar destination",
			cfg:  func(c *Config) { c.Copy.Dest = StoreConfig{Tar: "/x.tar", Layout: "flat"} },
			run:  SkopeoCopyRun{Refs: good},
			want: []string{
				`destination: tar store "/x.tar" is read-only: ` +
					"the destination store must take writes",
			},
		},
		{
			name: "url destination without write",
			cfg: func(c *Config) {
				c.Copy.Dest = StoreConfig{Url: "http://127.0.0.1:9/s", Layout: "flat"}
			},
			run: SkopeoCopyRun{Refs: good},
			want: []string{
				"destination: a url store without --dest-url-write is read-only: " +
					"set --dest-url-write to copy to it",
			},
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
			name: "same far directory",
			cfg: func(c *Config) {
				c.Copy.Src = StoreConfig{Ssh: "h:/d", Layout: "flat"}
				c.Copy.Dest = StoreConfig{Ssh: "h:/d/./", Layout: "flat"}
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"the same store", "--src-ssh=h:/d"},
		},
		{
			name: "same far staged store",
			cfg: func(c *Config) {
				c.Copy.Src = StoreConfig{Ssh: "h", Layout: "registry"}
				c.Copy.Dest = StoreConfig{Ssh: "h", Layout: "registry"}
			},
			run:  SkopeoCopyRun{Refs: good},
			want: []string{"the same store", "--src-ssh=h"},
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
			want: []string{
				`--all needs the source store layout "flat" or "modified-oci"`,
				"set --src-layout",
			},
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
			// The reference grammar gives a ref without tag and digest the
			// default tag latest, and both sides name it.
			name:    "remote to store by a ref without tag and digest",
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

	got, err := readRefsFile(t.Context(), file, nil)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("readRefsFile(file) = %q, %v; want %q", got, err, want)
	}

	got, err = readRefsFile(t.Context(), "-", strings.NewReader(text))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("readRefsFile(-) = %q, %v; want %q", got, err, want)
	}

	if _, err := readRefsFile(t.Context(), "-", nil); err == nil {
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

		if _, d, ok := strings.Cut(argv[len(argv)-2], "@"); ok {
			referrers[ocidigest.Digest(d)] = true
		}
	}

	for _, m := range [][]byte{img.ofIndex, img.ofOfIndex, img.ofPlatform} {
		if !referrers[ocidigest.Digest(digest(m))] {
			t.Errorf("referrer %s was not copied; copied %v", digest(m), referrers)
		}
	}
}

// TestSkopeoCopyAllOnlySkipped runs --all on a store whose only repository
// has no registry host. The message names that cause, because the store does
// hold a tag.
func TestSkopeoCopyAllOnlySkipped(t *testing.T) {
	bin, out := fakeSkopeo(t)

	src := StoreConfig{Dir: filepath.Join(t.TempDir(), "src"), Layout: "flat"}

	sess := startTestSession(t, storeOnly(src), SessionOption{})
	if resp, body := pushImage(
		t,
		"http://"+sess.Addr(),
		"library/plain",
		"v1",
	); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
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
		"no image to copy: store directory " + strconv.Quote(src.Dir) +
			" holds no repository whose name starts with a registry host\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("skopeo ran %d times", n)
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

	ctx := cancelWhenStarted(t, out)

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

// TestSkopeoCopySameStoreSymlink refuses a destination that reaches the
// source directory through a symlink.
func TestSkopeoCopySameStoreSymlink(t *testing.T) {
	bin, out := fakeSkopeo(t)

	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")

	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(tmp, "link")
	if err := os.Symlink(srcDir, link); err != nil {
		t.Fatal(err)
	}

	cfg := skopeoTestConfig(
		StoreConfig{Dir: srcDir, Layout: "registry"},
		StoreConfig{Dir: link, Layout: "registry"},
	)
	cfg.Skopeo.Bin = bin

	code, err := SkopeoCopy(t.Context(), cfg, SkopeoCopyRun{Refs: []string{testRepo + ":v1"}})
	if err == nil || code != 0 || !strings.Contains(err.Error(), "the same store") {
		t.Errorf("SkopeoCopy = %d, %v; want the refusal of the same store", code, err)
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("skopeo ran %d times", n)
	}
}

// TestSkopeoCopyStartFails lets one side fail to start on a store that holds
// another layout than the default one, and checks the flag the error names
// and what the failure leaves behind.
func TestSkopeoCopyStartFails(t *testing.T) {
	refs := []string{testRepo + ":v1"}

	t.Run("source", func(t *testing.T) {
		bin, out := fakeSkopeo(t)

		destDir := filepath.Join(t.TempDir(), "dest")
		cfg := skopeoTestConfig(
			StoreConfig{Dir: pushedStore(t, "flat"), Layout: "registry"},
			StoreConfig{Dir: destDir, Layout: "flat"},
		)
		cfg.Skopeo.Bin = bin

		code, err := SkopeoCopy(t.Context(), cfg, SkopeoCopyRun{Refs: refs})
		if err == nil || code != 0 {
			t.Fatalf("SkopeoCopy = %d, %v; want the layout refusal", code, err)
		}

		for _, want := range []string{"source: ", "set --src-layout flat"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want %q in it", err, want)
			}
		}

		if _, err := os.Stat(destDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("destination directory after a failed source: %v, want it absent", err)
		}

		if n := fakeCalls(t, out); n != 0 {
			t.Errorf("skopeo ran %d times", n)
		}
	})

	t.Run("destination", func(t *testing.T) {
		if _, err := os.Stat("/proc/self/fd"); err != nil {
			t.Skip("no /proc/self/fd to count open files")
		}

		bin, out := fakeSkopeo(t)

		archive := tarStore(t, pushedStore(t, "flat"), "./")
		cfg := skopeoTestConfig(
			StoreConfig{Tar: archive, Layout: "flat"},
			StoreConfig{Dir: pushedStore(t, "flat"), Layout: "registry"},
		)
		cfg.Skopeo.Bin = bin

		code, err := SkopeoCopy(t.Context(), cfg, SkopeoCopyRun{Refs: refs})
		if err == nil || code != 0 {
			t.Fatalf("SkopeoCopy = %d, %v; want the layout refusal", code, err)
		}

		for _, want := range []string{"destination: ", "set --dest-layout flat"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want %q in it", err, want)
			}
		}

		// The source starts first, so the session of the tar source was open
		// when the destination failed.
		if n := openCount(t, archive); n != 0 {
			t.Errorf("open handles of the source tar file: %d, want 0", n)
		}

		if n := fakeCalls(t, out); n != 0 {
			t.Errorf("skopeo ran %d times", n)
		}
	})
}

// TestSkopeoCopyCancelBeforeStart ends ctx before the first copy and checks
// that no server starts.
func TestSkopeoCopyCancelBeforeStart(t *testing.T) {
	setup := func(t *testing.T) (cfg Config, destDir, out string) {
		bin, out := fakeSkopeo(t)

		destDir = filepath.Join(t.TempDir(), "dest")
		cfg = skopeoTestConfig(StoreConfig{}, StoreConfig{Dir: destDir, Layout: "flat"})
		cfg.Copy.SrcRemote = true
		cfg.Skopeo.Bin = bin

		return cfg, destDir, out
	}

	assertNothingRan := func(t *testing.T, code int, err error, destDir, out string) {
		t.Helper()

		if !errors.Is(err, context.Canceled) || code != 0 {
			t.Errorf("skopeoCopy = %d, %v; want context.Canceled", code, err)
		}

		if _, err := os.Stat(destDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("destination directory: %v, want it absent", err)
		}

		if n := fakeCalls(t, out); n != 0 {
			t.Errorf("skopeo ran %d times", n)
		}
	}

	t.Run("stdin that never ends", func(t *testing.T) {
		cfg, destDir, out := setup(t)

		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}

		// Closing the write end lets the left reader of the refs end.
		t.Cleanup(func() {
			_ = w.Close()
			_ = r.Close()
		})

		if _, err := w.WriteString("docker.io/library/a:1\n"); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)

		done := make(chan struct{})

		var (
			code   int
			runErr error
		)

		go func() {
			defer close(done)

			code, runErr = SkopeoCopy(ctx, cfg, SkopeoCopyRun{RefsFile: "-", Stdin: r})
		}()

		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("SkopeoCopy still reads stdin 10s after ctx ended")
		}

		assertNothingRan(t, code, runErr, destDir, out)
	})

	t.Run("after the refs", func(t *testing.T) {
		cfg, destDir, out := setup(t)

		file := filepath.Join(t.TempDir(), "refs.txt")
		if err := os.WriteFile(file, []byte("docker.io/library/a:1\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		code, err := SkopeoCopy(ctx, cfg, SkopeoCopyRun{RefsFile: file})
		assertNothingRan(t, code, err, destDir, out)
	})
}

// TestSkopeoCopyWrapperFailure lets skopeo vanish after the first of three
// refs, and checks that the report of the run precedes the error.
func TestSkopeoCopyWrapperFailure(t *testing.T) {
	bin, out := fakeSkopeo(t)
	t.Setenv("FAKE_SKOPEO_REMOVE", "1")

	cfg := skopeoTestConfig(
		StoreConfig{},
		StoreConfig{Dir: filepath.Join(t.TempDir(), "dest"), Layout: "flat"},
	)
	cfg.Copy.SrcRemote = true
	cfg.Skopeo.Bin = bin

	stderr := &lockedBuffer{}

	code, err := SkopeoCopy(t.Context(), cfg, SkopeoCopyRun{
		Refs:   []string{"docker.io/library/a:1", "docker.io/library/b:1", "docker.io/library/c:1"},
		Stderr: stderr,
	})
	if err == nil || code != 0 || !strings.Contains(err.Error(), "skopeo: start ") {
		t.Fatalf("SkopeoCopy = %d, %v; want the failed start of skopeo", code, err)
	}

	for _, want := range []string{
		"skopeo copy: failed: docker.io/library/b:1: " + err.Error() + "\n",
		"skopeo copy: 1 of 3 images copied, 1 failed, 1 not started\n",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("skopeo ran %d times, want 1", n)
	}
}

// TestSkopeoCopyReferrerFails fails the copy of the first referrer of an
// image, and checks that the image fails, that its other referrers are
// skipped and that the next image still runs.
func TestSkopeoCopyReferrerFails(t *testing.T) {
	bin, out := fakeSkopeo(t)

	tmp := t.TempDir()
	src := StoreConfig{Dir: filepath.Join(tmp, "src"), Layout: "registry"}
	seedSkopeoImage(t, src, testRepo, "multi")

	sess := startTestSession(t, storeOnly(src), SessionOption{})
	if resp, body := pushImage(
		t,
		"http://"+sess.Addr(),
		testRepo,
		"v1",
	); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
	}

	referrers, err := storeReferrers(t.Context(), sess.Handler(), testRepo, "multi")
	if err != nil {
		t.Fatal(err)
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	if len(referrers) != 3 {
		t.Fatalf("referrers of the image: %v, want 3", referrers)
	}

	t.Setenv("FAKE_SKOPEO_FAIL", "@"+referrers[0].String())

	cfg := skopeoTestConfig(src, StoreConfig{Dir: filepath.Join(tmp, "dest"), Layout: "flat"})
	cfg.Skopeo.Bin = bin

	stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{
		Refs: []string{testRepo + ":multi", testRepo + ":v1"},
	}, 1)

	for _, want := range []string{
		"  referrer 1/3 " + referrers[0].String() + "\n",
		"copy 2/2 " + testRepo + ":v1\n",
		"skopeo copy: failed: " + testRepo + ":multi: referrer " + referrers[0].String() +
			": skopeo exited with 3\n",
		"skopeo copy: 1 of 2 images copied, 1 failed\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	if strings.Contains(stderr, "  referrer 2/3 ") {
		t.Errorf("stderr:\n%s\nwant no referrer after the failed one", stderr)
	}

	// The image, its first referrer and the next image.
	if n := fakeCalls(t, out); n != 3 {
		t.Fatalf("skopeo ran %d times, want 3", n)
	}

	if argv := fakeArgvOf(t, out, "argv.3"); !strings.HasSuffix(argv[len(argv)-2], ":v1") {
		t.Errorf("run 3: argv = %q, want the copy of %s:v1", argv, testRepo)
	}
}

// TestSkopeoCopyReferrerListFails lets the fake skopeo report the copy of an
// image the source store does not hold, so that the referrer listing fails.
func TestSkopeoCopyReferrerListFails(t *testing.T) {
	bin, _ := fakeSkopeo(t)

	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")

	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := skopeoTestConfig(
		StoreConfig{Dir: srcDir, Layout: "registry"},
		StoreConfig{Dir: filepath.Join(tmp, "dest"), Layout: "flat"},
	)
	cfg.Skopeo.Bin = bin

	stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{Refs: []string{"docker.io/library/absent:v1"}}, 1)

	for _, want := range []string{
		"skopeo copy: failed: docker.io/library/absent:v1: list the referrers: ",
		"skopeo copy: 0 of 1 images copied, 1 failed\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}
}

// TestSkopeoCopyAllEmpty copies every tag of a store that holds none. The
// run succeeds, runs no skopeo and says that there is nothing to copy.
func TestSkopeoCopyAllEmpty(t *testing.T) {
	bin, out := fakeSkopeo(t)

	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")

	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := skopeoTestConfig(
		StoreConfig{Dir: srcDir, Layout: "flat"},
		StoreConfig{Dir: filepath.Join(tmp, "dest"), Layout: "flat"},
	)
	cfg.Skopeo.Bin = bin

	stderr := runSkopeoCopy(t, cfg, SkopeoCopyRun{All: true}, 0)

	want := "skopeo copy: no image to copy: store directory " + strconv.Quote(srcDir) +
		" holds no tag\n"
	if stderr != want {
		t.Errorf("stderr:\n%s\nwant\n%s", stderr, want)
	}

	if n := fakeCalls(t, out); n != 0 {
		t.Errorf("skopeo ran %d times", n)
	}
}

// TestSkopeoCopyCancelStoreSource ends ctx while the first of two images of
// a source store copies, and checks that neither its referrers nor the
// second image start.
func TestSkopeoCopyCancelStoreSource(t *testing.T) {
	bin, out := fakeSkopeo(t)
	t.Setenv("FAKE_SKOPEO_SLEEP", "30")

	tmp := t.TempDir()
	src := StoreConfig{Dir: filepath.Join(tmp, "src"), Layout: "registry"}
	seedSkopeoImage(t, src, testRepo, "multi")

	cfg := skopeoTestConfig(src, StoreConfig{Dir: filepath.Join(tmp, "dest"), Layout: "flat"})
	cfg.Skopeo.Bin = bin

	stderr := &lockedBuffer{}

	code, err := skopeoCopy(cancelWhenStarted(t, out), cfg, SkopeoCopyRun{
		Refs:   []string{testRepo + ":multi", testRepo + ":v1"},
		Stderr: stderr,
	}, skopeoPlan{termGrace: 50 * time.Millisecond, killGrace: time.Second})

	if !errors.Is(err, context.Canceled) || code != 0 {
		t.Errorf("skopeoCopy = %d, %v; want context.Canceled", code, err)
	}

	if n := fakeCalls(t, out); n != 1 {
		t.Errorf("skopeo ran %d times, want 1", n)
	}

	for _, want := range []string{
		"failed: " + testRepo + ":multi: skopeo exited with 143", "1 not started",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr:\n%s\nwant %q", stderr, want)
		}
	}

	if strings.Contains(stderr.String(), "  referrer ") {
		t.Errorf("stderr:\n%s\nwant no referrer copy", stderr)
	}
}

// fakeSkopeoScript counts its calls in $FAKE_SKOPEO_OUT.count and keeps the
// arguments of call n in $FAKE_SKOPEO_OUT.argv.<n>. With $FAKE_SKOPEO_REMOVE
// it deletes itself, so that the next call does not start. It exits 3 when
// an argument contains $FAKE_SKOPEO_FAIL, and prints an Error line then. A
// call whose subcommand is $FAKE_SKOPEO_KILL ends itself with SIGTERM. With
// $FAKE_SKOPEO_SLEEP it creates $FAKE_SKOPEO_OUT.started and the sleep
// replaces it; $FAKE_SKOPEO_SLEEP_CALL limits that to call n.
//
// standalone-sign writes "fakesig|<identity>|<key>|" and the manifest to the
// file of -o. standalone-verify accepts such a signature when it names the
// identity and a key of the fingerprint list, any key for "any", and is
// followed by the manifest; it prints an Error line and exits 1 otherwise.
const fakeSkopeoScript = `#!/bin/sh
out="$FAKE_SKOPEO_OUT"
n=$(( $(cat "$out.count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$out.count"
printf '%s\0' "$@" > "$out.argv.$n"
if [ -n "$FAKE_SKOPEO_REMOVE" ]; then
  rm -f "$0"
fi
if [ -n "$FAKE_SKOPEO_FAIL" ]; then
  for a in "$@"; do
    case "$a" in *"$FAKE_SKOPEO_FAIL"*) echo "Error: fake failure" >&2; exit 3 ;; esac
  done
fi
if [ -n "$FAKE_SKOPEO_KILL" ] && [ "$1" = "$FAKE_SKOPEO_KILL" ]; then
  kill -TERM $$
  sleep 5
  exit 9
fi
sleep_call="${FAKE_SKOPEO_SLEEP_CALL:-$n}"
if [ -n "$FAKE_SKOPEO_SLEEP" ] && [ "$n" = "$sleep_call" ]; then
  : > "$out.started"
  exec sleep "$FAKE_SKOPEO_SLEEP"
fi
case "$1" in
standalone-sign)
  { printf 'fakesig|%s|%s|' "$3" "$4"; cat "$2"; } > "$6"
  ;;
standalone-verify)
  shift
  if [ "$1" = --public-key-file ]; then shift 2; fi
  keys=$(printf '%s' "$3" | tr , ' ')
  if [ "$3" = any ]; then
    keys=$(sed -n '1s/^fakesig|[^|]*|\([^|]*\)|.*/\1/p' "$4")
  fi
  for k in $keys; do
    if { printf 'fakesig|%s|%s|' "$2" "$k"; cat "$1"; } | cmp -s - "$4"; then
      echo "Signature verified using fingerprint $k"
      exit 0
    fi
  done
  echo "Error: verifying signature: fake rejection" >&2
  exit 1
  ;;
esac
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

// cancelWhenStarted returns a context that ends once the fake skopeo that
// records to out has started its sleep.
func cancelWhenStarted(t *testing.T, out string) context.Context {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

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

	return ctx
}

func TestSameSshStore(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"h:/d", "h:/d/", true},
		{"h:/d", "h:/x/../d", true},
		{"h:d", "h:./d", true},
		{"h", "h", true},
		{"h", "h:/d", false},
		{"h:/d", "g:/d", false},
		// Only the far node resolves these, so they stay apart.
		{"u@h:/d", "h:/d", false},
		{"h:d", "h:/home/u/d", false},
	} {
		if got := sameSshStore(tc.a, tc.b); got != tc.want {
			t.Errorf("sameSshStore(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
