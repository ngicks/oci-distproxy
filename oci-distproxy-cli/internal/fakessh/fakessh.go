//go:build linux || darwin

// Package fakessh stands in for the ssh command in tests, so that no test
// needs an sshd, a network or a file of the user.
//
// A test binary runs Main when it starts under the name Name, through a
// symlink to itself. A name, unlike a variable of the environment, does not
// reach the far command that Main runs, which may be the same test binary
// under another name.
package fakessh

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pkg/sftp/v2"
	"github.com/pkg/sftp/v2/localfs"
)

// Name is the base name under which a test binary runs Main.
const Name = "ssh"

// The variables of the environment that steer Main.
const (
	// EnvPids names a file that gets the process id of each run, one line
	// each, before the run serves anything.
	EnvPids = "FAKE_SSH_PIDS"
	// EnvUmask is the octal umask of the run. It reaches the far command
	// and the SFTP server.
	EnvUmask = "FAKE_SSH_UMASK"
	// EnvNoSftp, when not empty, makes the far node lack an SFTP subsystem.
	EnvNoSftp = "FAKE_SSH_NO_SFTP"
	// EnvSftpHang names a file that an SFTP session creates before it waits
	// without an answer until a signal ends it.
	EnvSftpHang = "FAKE_SSH_SFTP_HANG"
	// EnvFar holds NAME=VALUE lines that the far command gets on top of the
	// environment of the run, so that the far node can differ from this one,
	// e.g. in its podman storage and its cache directory.
	EnvFar = "FAKE_SSH_FAR_ENV"
)

// Main runs ssh with args, the arguments after the program name, and
// returns the exit code. It takes two forms, as the wrapper uses ssh:
//
//	ssh -s <host> sftp       serves SFTP on stdin and stdout from the local file system
//	ssh <host> <command>...  replaces itself with sh -c 'exec <command>...'
//
// Any other option fails with 255, as ssh fails on its own errors. The host
// is not checked. The command words join with spaces, as ssh joins them.
func Main(args []string) int {
	if err := setup(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "fake ssh: %v\n", err)
		return 255
	}

	switch {
	case len(args) == 3 && args[0] == "-s":
		return subsystem(args[2])
	case len(args) >= 2 && !strings.HasPrefix(args[0], "-"):
		return command(strings.Join(args[1:], " "))
	}

	_, _ = fmt.Fprintf(os.Stderr, "fake ssh: unsupported arguments %q\n", args)

	return 255
}

func setup() error {
	if mask := os.Getenv(EnvUmask); mask != "" {
		m, err := strconv.ParseUint(mask, 8, 32)
		if err != nil {
			return fmt.Errorf("%s: %w", EnvUmask, err)
		}

		syscall.Umask(int(m))
	}

	pids := os.Getenv(EnvPids)
	if pids == "" {
		return nil
	}

	f, err := os.OpenFile(pids, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(f, os.Getpid())

	return errors.Join(err, f.Close())
}

// command replaces the process with the far command line, so that a signal
// to the fake ssh reaches the far command as the end of the connection
// would.
func command(line string) int {
	sh, err := exec.LookPath("sh")
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "fake ssh: %v\n", err)
		return 255
	}

	err = syscall.Exec(sh, []string{"sh", "-c", "exec " + line}, farEnviron())
	_, _ = fmt.Fprintf(os.Stderr, "fake ssh: exec %s: %v\n", sh, err)

	return 255
}

// farEnviron returns the environment of the run with the lines of EnvFar in
// place of the variables they name, and without EnvFar.
func farEnviron() []string {
	replaced := map[string]bool{EnvFar: true}

	var extra []string

	for kv := range strings.Lines(os.Getenv(EnvFar)) {
		kv = strings.TrimSuffix(kv, "\n")
		if name, _, ok := strings.Cut(kv, "="); ok {
			replaced[name] = true

			extra = append(extra, kv)
		}
	}

	env := make([]string, 0, len(os.Environ())+len(extra))

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !replaced[name] {
			env = append(env, kv)
		}
	}

	return append(env, extra...)
}

func subsystem(name string) int {
	if name != "sftp" || os.Getenv(EnvNoSftp) != "" {
		// The message of OpenSSH for a subsystem the server refuses.
		_, _ = fmt.Fprintln(os.Stderr, "subsystem request failed on channel 0")
		return 1
	}

	if ready := os.Getenv(EnvSftpHang); ready != "" {
		if err := os.WriteFile(ready, nil, 0o644); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "fake ssh: %v\n", err)
			return 255
		}

		for {
			time.Sleep(time.Hour)
		}
	}

	srv := &sftp.Server{Handler: &localfs.ServerHandler{}}
	if err := srv.Serve(stdio{Reader: os.Stdin, WriteCloser: os.Stdout}); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "fake ssh: sftp: %v\n", err)
		return 255
	}

	return 0
}

// stdio is the connection of the SFTP server.
type stdio struct {
	io.Reader
	io.WriteCloser
}
