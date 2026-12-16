package distproxy

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot-adapter/sftpfs"
	"github.com/pkg/sftp/v2"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// sshRemote names the programs that carry an --ssh store.
type sshRemote struct {
	// bin is the local ssh executable.
	bin string
	// farBin is the oci-distproxy executable on the far node.
	farBin string
}

// openSshStore opens the store directory of another node that loc names as
// <host>[:<dir>]. Without a dir it is the staged store of the far node, which
// holds the registry layout only.
//
// Two ssh commands carry the store. The first runs store hold of the far
// oci-distproxy, which takes the lock of the far store directory, shared
// with readOnly and exclusive without it, and prints the absolute
// directory. Without readOnly it also creates a missing directory. The store
// of the config file and the environment of the far node does not change
// the directory: store hold gets --store-flags-only. The staged.dir of the
// far node still locates its staged store. The
// second runs the SFTP subsystem, and the store reads and writes the far
// directory through it. The wrapper passes ssh no option that changes the
// connection, so every setting of the ssh configuration of the user applies.
//
// close ends the SFTP session first and the hold after it, so the far lock
// outlives every access. The end of ctx ends the open with an error that
// wraps the cause of ctx. Both commands end on every failed open.
//
// ssh runs in the foreground process group of the terminal, so Ctrl-C ends
// both commands as it ends the wrapper, and OpenSSH then exits with 255.
// close with interrupted takes an end by signal or with a status other than
// 0 as that interrupt. Without interrupted such an end is an error, because
// a command that died during the run may have cut the store short.
func openSshStore(
	ctx context.Context,
	loc string,
	layout exportlayout.Layout,
	remote sshRemote,
	readOnly bool,
	flags storeFlags,
	stderr io.Writer,
) (_ openedStore, err error) {
	host, dir, err := parseSshLocation(loc, flags)
	if err != nil {
		return openedStore{}, err
	}

	if dir == "" && layout != exportlayout.Registry {
		return openedStore{}, fmt.Errorf(
			"%s %s names the staged store of the far node, which has the layout %q, "+
				"and the configured layout is %q: name a store directory with %s %s:<dir>",
			flags.flag("ssh"), loc, exportlayout.Registry, layout, flags.flag("ssh"), host,
		)
	}

	sshBin, err := remote.look()
	if err != nil {
		return openedStore{}, err
	}

	hold, farDir, err := startFarHold(ctx, sshBin, host, dir, remote.farBin, readOnly, stderr)
	if err != nil {
		return openedStore{}, err
	}

	defer func() {
		if err != nil {
			_, _ = hold.stop(sshStopGrace)
		}
	}()

	session, client, err := startSftp(ctx, sshBin, host, stderr)
	if err != nil {
		return openedStore{}, err
	}

	fsys := vroot.Widen(sftpfs.New(client, farDir))
	if readOnly {
		// The far server takes every write the protocol allows. The wrapper
		// stops any write the registry or the export driver would make on
		// its own, as for a local store directory.
		fsys = vroot.Widen(vroot.NewReadOnlyFs(fsys))
	}

	return openedStore{
		inner:    vrootdriver.New(fsys, vrootdriver.WithWriteBufferSize(sshWriteBuffer)),
		location: fmt.Sprintf("store directory %q on %s", farDir, host),
		close: func(interrupted bool) error {
			_ = client.Close()

			return errors.Join(session.close(interrupted), hold.close(interrupted))
		},
	}, nil
}

// sshWriteBuffer is the write buffer of the driver of an --ssh store. Each
// SFTP write request costs a round trip to the far node. The client sends
// the parts of one large write as concurrent requests, up to 64 at a time,
// so a 4 MiB buffer keeps the requests of a blob upload in flight together
// in place of one 32 KiB request per round trip.
const sshWriteBuffer = 4 << 20

// look resolves the local ssh executable of r and refuses r without a far
// executable.
func (r sshRemote) look() (string, error) {
	sshBin, err := lookBin("ssh", r.bin, "--ssh-bin or ssh.bin")
	if err != nil {
		return "", err
	}

	if r.farBin == "" {
		return "", errors.New(
			"no oci-distproxy executable of the far node: set --remote-bin or scp.remote_bin",
		)
	}

	return sshBin, nil
}

// parseSshLocation splits loc, <host>[:<dir>], at its first colon into the
// host and the dir. dir is empty without a colon.
func parseSshLocation(loc string, flags storeFlags) (host, dir string, err error) {
	host, dir, hasDir := strings.Cut(loc, ":")

	switch {
	case host == "":
		return "", "", fmt.Errorf(
			"%s %q names no host: give <host>[:<dir>]",
			flags.flag("ssh"),
			loc,
		)
	case strings.HasPrefix(loc, "["):
		// The first colon of a bracketed IPv6 address would split the host.
		return "", "", fmt.Errorf(
			"%s %q: a bracketed IPv6 address is not supported: "+
				"name the address with a Host alias in ~/.ssh/config",
			flags.flag("ssh"), loc,
		)
	case strings.HasPrefix(host, "-"):
		return "", "", fmt.Errorf(
			"%s %q: the host starts with -, which ssh would read as an option",
			flags.flag("ssh"), loc,
		)
	case hasDir && dir == "":
		return "", "", fmt.Errorf(
			"%s %q: the directory after the colon is empty: give a directory, "+
				"or leave out the colon for the staged store of the far node",
			flags.flag("ssh"), loc,
		)
	}

	return host, dir, nil
}

// sshStopGrace is the wait for an ssh command to end after its stdin closed,
// and again after SIGTERM, before it is killed.
const sshStopGrace = 10 * time.Second

// startFarHold starts store hold of the far oci-distproxy farBin through ssh
// and returns the command and the absolute store directory of the line that
// store hold prints once it holds the lock. The hold lasts until the stdin of
// the command closes, and the close of stdin also ends a wait for the lock.
func startFarHold(
	ctx context.Context,
	sshBin, host, dir, farBin string,
	readOnly bool,
	stderr io.Writer,
) (*sshCommand, string, error) {
	farArgs := []string{farBin, "store", "hold", "--store-flags-only"}
	if dir != "" {
		// One word with =, so that a dir that starts with - stays a value.
		farArgs = append(farArgs, "--dir="+dir)
	}

	if readOnly {
		farArgs = append(farArgs, "--read-only")
	}

	tail := &tailBuffer{limit: farStderrTail}

	hold, err := startSshCommand(
		fmt.Sprintf("store hold on %s", host), sshBin, []string{host, shellQuote(farArgs)},
		teeStderr(stderr, tail),
	)
	if err != nil {
		return nil, "", err
	}

	// No read of a pipe can be cancelled. SIGTERM ends ssh, and the read
	// then sees the end of the pipe.
	stopTerm := context.AfterFunc(ctx, hold.terminate)

	line, readErr := bufio.NewReader(hold.stdout).ReadBytes('\n')

	// The read may end before the function of AfterFunc starts.
	if !stopTerm() || ctx.Err() != nil {
		_, _ = hold.stop(0)

		return nil, "", fmt.Errorf("%s: %w", hold.name, context.Cause(ctx))
	}

	farDir, err := parseHoldLine(line, readErr)
	if err != nil {
		end, stopErr := hold.stop(sshStopGrace)

		// A signal of the terminal reaches ssh as well, and ssh may end
		// before ctx does.
		if ctx.Err() != nil {
			return nil, "", fmt.Errorf("%s: %w", hold.name, context.Cause(ctx))
		}

		if stopErr != nil {
			return nil, "", errors.Join(err, stopErr)
		}

		return nil, "", farHoldError(hold.name, host, farBin, end, tail.String(), err)
	}

	return hold, farDir, nil
}

// parseHoldLine returns the store directory of the StoreHoldLine line.
// readErr is the error of the read of line.
func parseHoldLine(line []byte, readErr error) (string, error) {
	if len(line) == 0 && readErr != nil {
		return "", fmt.Errorf("no store hold line: %w", readErr)
	}

	var held StoreHoldLine
	if err := json.Unmarshal(line, &held); err != nil {
		return "", fmt.Errorf("the output %q is no store hold line: %w", line, err)
	}

	if !path.IsAbs(held.Dir) {
		return "", fmt.Errorf("the store hold line %q names no absolute directory", line)
	}

	return held.Dir, nil
}

// farHoldError explains a store hold that printed no usable line. The exit
// status 127 of a shell means a command it did not find, and 126 one it
// could not run. ssh exits with 255 on its own failure. store hold and ssh
// print their messages to stderr, which the user sees above this error.
// stderrTail is the end of that stderr.
func farHoldError(name, host, farBin string, end childEnd, stderrTail string, err error) error {
	switch {
	case isFarBinMissing(end):
		return farBinMissingError(name, host, farBin, end)
	case isFarTooOld(end, stderrTail):
		return fmt.Errorf("%w: %w", farTooOldError(name, host, farBin), err)
	case end.code == 255:
		return fmt.Errorf("%s: ssh failed with exit status 255: %w", name, err)
	}

	return fmt.Errorf("%s: exited with status %d: %w", name, end.code, err)
}

// isFarBinMissing reports the exit status of a far shell that did not find
// or could not run the far command.
func isFarBinMissing(end childEnd) bool {
	return end.signal == 0 && (end.code == 127 || end.code == 126)
}

func farBinMissingError(name, host, farBin string, end childEnd) error {
	return fmt.Errorf(
		"%s: the far node %s has no executable oci-distproxy %q (exit status %d): "+
			"install oci-distproxy there or set --remote-bin or scp.remote_bin",
		name, host, farBin, end.code,
	)
}

// startSftp starts the SFTP subsystem of host through ssh and returns the
// command and the client over its pipes.
func startSftp(
	ctx context.Context,
	sshBin, host string,
	stderr io.Writer,
) (*sshCommand, *sftp.Client, error) {
	session, err := startSshCommand(
		fmt.Sprintf("sftp session on %s", host), sshBin, []string{"-s", host, "sftp"}, stderr,
	)
	if err != nil {
		return nil, nil, err
	}

	// The handshake returns on the end of ctx, but its read of stdout stays
	// until ssh ends.
	stopTerm := context.AfterFunc(ctx, session.terminate)

	client, err := sftp.NewClientPipe(ctx, session.stdout, session.stdin)

	// The handshake returns on the end of ctx before the function of
	// AfterFunc may start.
	if !stopTerm() || ctx.Err() != nil {
		if client != nil {
			_ = client.Close()
		}

		_, _ = session.stop(0)

		return nil, nil, fmt.Errorf("%s: %w", session.name, context.Cause(ctx))
	}

	if err != nil {
		end, stopErr := session.stop(sshStopGrace)

		// A signal of the terminal reaches ssh as well, and ssh may end
		// before ctx does.
		if ctx.Err() != nil {
			return nil, nil, fmt.Errorf("%s: %w", session.name, context.Cause(ctx))
		}

		if stopErr != nil {
			return nil, nil, errors.Join(err, stopErr)
		}

		return nil, nil, fmt.Errorf(
			"%s: no SFTP session (exit status %d): the far node may have no SFTP subsystem: %w",
			session.name, end.code, err,
		)
	}

	return session, client, nil
}

// sshCommand is a running ssh command with pipes on its stdin and stdout.
type sshCommand struct {
	// name prefixes the errors, e.g. "store hold on host".
	name   string
	bin    string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
}

// startSshCommand starts sshBin with args, with its stderr on stderr. ssh
// asks for a password on the terminal, so the pipe on stdin does not stop
// it.
func startSshCommand(name, sshBin string, args []string, stderr io.Writer) (*sshCommand, error) {
	cmd := exec.Command(sshBin, args...)
	cmd.Stderr = stderr
	cmd.WaitDelay = childWaitDelay

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%s: start %s: %w", name, sshBin, err)
	}

	return &sshCommand{name: name, bin: sshBin, cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

// terminate sends SIGTERM to c.
func (c *sshCommand) terminate() {
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
}

// stop closes the stdin of c and waits for c to end. It sends SIGTERM after
// termGrace and kills c after sshStopGrace more.
func (c *sshCommand) stop(termGrace time.Duration) (childEnd, error) {
	_ = c.stdin.Close()

	// waitChild counts the graces from the end of its ctx, which is now.
	ended, cancel := context.WithCancel(context.Background())
	cancel()

	waitErr := waitChild(ended, c.cmd, termGrace, sshStopGrace)

	return endOfChild(c.name, c.bin, c.cmd.ProcessState, waitErr)
}

// close stops c and returns the error of its end: a command that does not
// exit with 0 after its stdin closed failed, unless the run was interrupted.
func (c *sshCommand) close(interrupted bool) error {
	end, err := c.stop(sshStopGrace)

	switch {
	case err != nil:
		return err
	case interrupted:
		return nil
	case end.signal != 0:
		return fmt.Errorf("%s: ended by signal %v after its stdin closed", c.name, end.signal)
	case end.code != 0:
		return fmt.Errorf("%s: exited with status %d", c.name, end.code)
	}

	return nil
}

// shellQuote joins args into one command line for the far login shell. Each
// argument goes into single quotes, so the shell expands nothing in it.
func shellQuote(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}

	return strings.Join(quoted, " ")
}
