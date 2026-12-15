//go:build linux || darwin

package distproxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/fakessh"
)

// init runs the test binary as the fake ssh, or as the far oci-distproxy,
// when it starts through a symlink of that name. It runs before TestMain,
// which would start the tests.
func init() {
	switch filepath.Base(os.Args[0]) {
	case fakessh.Name:
		os.Exit(fakessh.Main(os.Args[1:]))
	case farBinName:
		os.Exit(farStoreHold(os.Args[1:]))
	}
}

// farBinName is the name of the far oci-distproxy of the tests.
const farBinName = "oci-distproxy"

// farStoreHold stands in for oci-distproxy store hold on the far node. This
// package cannot run the command tree, so it runs StoreHold with the
// arguments that openSshStore passes.
func farStoreHold(args []string) int {
	if len(args) < 2 || args[0] != "store" || args[1] != "hold" {
		_, _ = fmt.Fprintf(os.Stderr, "far oci-distproxy: unsupported arguments %q\n", args)
		return 2
	}

	cfg := DefaultConfig()

	var readOnly bool

	for _, a := range args[2:] {
		switch dir, ok := strings.CutPrefix(a, "--dir="); {
		case ok:
			cfg.Store.Dir = dir
		case a == "--read-only":
			readOnly = true
		case a == "--store-flags-only":
			// The far node of these tests has the default config only.
		default:
			_, _ = fmt.Fprintf(os.Stderr, "far oci-distproxy: unsupported argument %q\n", a)
			return 2
		}
	}

	err := StoreHold(context.Background(), cfg, StoreHoldRun{
		ReadOnly: readOnly, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 125
	}

	return 0
}

// fakeSsh is the fake ssh and the far oci-distproxy of one test.
type fakeSsh struct {
	remote sshRemote
	// pids is the file that gets the process id of each ssh command.
	pids string
}

// newFakeSsh links the fake ssh and the far oci-distproxy to the test
// binary. The far binary lies in a directory whose name holds a space and a
// single quote, so that the far command line must quote it. The umask of
// every ssh command is 027.
func newFakeSsh(t *testing.T) fakeSsh {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "far bin's")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	f := fakeSsh{
		remote: sshRemote{
			bin:    filepath.Join(dir, fakessh.Name),
			farBin: filepath.Join(dir, farBinName),
		},
		pids: filepath.Join(dir, "pids"),
	}

	for _, link := range []string{f.remote.bin, f.remote.farBin} {
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv(fakessh.EnvPids, f.pids)
	t.Setenv(fakessh.EnvUmask, "027")

	return f
}

// config returns a config with the store loc of the fake ssh.
func (f fakeSsh) config(loc string) Config {
	cfg := DefaultConfig()
	cfg.Store.Ssh = loc
	cfg.Ssh.Bin = f.remote.bin
	cfg.Scp.RemoteBin = f.remote.farBin

	return cfg
}

// assertGone fails unless want ssh commands ran and none of them exists any
// more. Every command ends before the function that started it returns, so
// no wait is needed.
func (f fakeSsh) assertGone(t *testing.T, want int) {
	t.Helper()

	b, err := os.ReadFile(f.pids)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	lines := strings.Fields(string(b))
	if len(lines) != want {
		t.Errorf("ssh ran %d times, want %d", len(lines), want)
	}

	for _, line := range lines {
		pid, err := strconv.Atoi(line)
		if err != nil {
			t.Fatal(err)
		}

		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("signal 0 to ssh %d = %v, want %v", pid, err, syscall.ESRCH)
		}
	}
}
