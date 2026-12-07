package distproxy

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestOrasRunCommandArgs(t *testing.T) {
	bin, out := fakeOras(t)
	store := StoreConfig{Dir: filepath.Join(t.TempDir(), "store"), Layout: "flat"}

	cfg := storeOnly(store)
	cfg.Oras.Bin = bin

	code, err := OrasRunCommand(t.Context(), cfg, OrasRun{
		Command: []string{"tag"},
		Args:    []string{"registry.corp:5000/team/app:v1", "v2", "--concurrency", "2"},
	})
	if err != nil || code != 0 {
		t.Fatalf("OrasRunCommand = %d, %v; want 0, nil", code, err)
	}

	argv := fakeArgvOf(t, out, "argv.1")
	if len(argv) != 6 || !slices.Equal(argv[:2], []string{"tag", "--plain-http"}) ||
		!strings.HasPrefix(argv[2], "127.0.0.1:") ||
		!strings.HasSuffix(argv[2], "/registry.corp_5000/team/app:v1") ||
		!slices.Equal(argv[3:], []string{"v2", "--concurrency", "2"}) {
		t.Errorf("argv = %q, want tag --plain-http <session>/registry.corp_5000/team/app:v1 "+
			"v2 --concurrency 2", argv)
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
			name: "unknown option", store: dir,
			run:  OrasRun{Command: []string{"discover"}, Args: []string{"--bogus", ref}},
			want: `oras discover: unknown option "--bogus"`,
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

// fakeOrasScript counts its calls in $FAKE_ORAS_OUT.count, keeps the
// arguments of call n in $FAKE_ORAS_OUT.argv.<n>, prints one line and exits
// with $FAKE_ORAS_EXIT. It fails the call when an argument contains
// $FAKE_ORAS_FAIL.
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
