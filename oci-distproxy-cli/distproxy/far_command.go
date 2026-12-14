package distproxy

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"strings"
)

// farCommand is a command of the far oci-distproxy that runs through ssh
// until it exits, such as scp far push.
type farCommand struct {
	// name prefixes the errors, e.g. "scp far push on host".
	name    string
	sshBin  string
	host    string
	farArgs []string
	stdout  io.Writer
	stderr  io.Writer
}

// farRun is how a farCommand ended.
type farRun struct {
	end childEnd
	// line is the ScpFarLine that the far command wrote first, or nil when
	// its stdout began with anything else.
	line *ScpFarLine
	// stderrTail is the end of the stderr of ssh and of the far command.
	stderrTail string
}

// runFarCommand runs c and returns how it ended. The error reports a
// command that does not start or whose end is unknown.
//
// The far command gets a pipe on its stdin that stays open until ctx ends.
// sshd passes no signal to a far command, and the EOF of its stdin is the
// only interrupt the far node sees. SIGTERM ends ssh sshStopGrace later.
//
// The stdout of the far command after its ScpFarLine goes to c.stdout. A
// stdout without that line goes nowhere, because an old far oci-distproxy
// answers an unknown command with its help.
func runFarCommand(ctx context.Context, c farCommand) (farRun, error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return farRun{}, fmt.Errorf("%s: %w", c.name, err)
	}

	defer func() {
		_ = stdinR.Close()
		_ = stdinW.Close()
	}()

	stopClose := context.AfterFunc(ctx, func() { _ = stdinW.Close() })
	defer stopClose()

	stdout := &farLineWriter{out: c.stdout}
	tail := &tailBuffer{limit: farStderrTail}

	end, err := runChildEnd(ctx, childProcess{
		name:      c.name,
		bin:       c.sshBin,
		args:      []string{c.host, shellQuote(c.farArgs)},
		stdin:     stdinR,
		stdout:    stdout,
		stderr:    teeStderr(c.stderr, tail),
		termGrace: sshStopGrace,
		killGrace: sshStopGrace,
	})

	return farRun{end: end, line: stdout.line, stderrTail: tail.String()}, err
}

// farStderrTail bounds the stderr that a far command keeps to tell an old
// far oci-distproxy.
const farStderrTail = 4 << 10

// teeStderr returns a writer to stderr and tail. A nil stderr writes to tail
// only.
func teeStderr(stderr io.Writer, tail *tailBuffer) io.Writer {
	if stderr == nil {
		return tail
	}

	return io.MultiWriter(stderr, tail)
}

// isFarTooOld reports the end of a far oci-distproxy that printed no line
// because it does not know the command or a flag of it. Such a binary prints
// the help of the parent command and exits with 0, or names the unknown
// command or flag on stderr.
func isFarTooOld(end childEnd, stderrTail string) bool {
	return end.signal == 0 && (end.code == 0 ||
		strings.Contains(stderrTail, "unknown flag: ") ||
		strings.Contains(stderrTail, "unknown command "))
}

func farTooOldError(name, host, farBin string) error {
	return fmt.Errorf(
		"%s: the far oci-distproxy %q on %s is too old for this command: "+
			"install the oci-distproxy of this node there, or set --remote-bin or "+
			"scp.remote_bin to a newer one",
		name, farBin, host,
	)
}

// farLineWriter takes the first line of the stdout of a far command and
// passes the rest to out once that line is an ScpFarLine.
type farLineWriter struct {
	out  io.Writer
	buf  []byte
	done bool
	line *ScpFarLine
}

// farLineLimit bounds the first line. An ScpFarLine is much shorter.
const farLineLimit = 4 << 10

func (w *farLineWriter) Write(p []byte) (int, error) {
	n := len(p)

	if !w.done {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.buf = append(w.buf, p...)
			w.done = len(w.buf) > farLineLimit

			return n, nil
		}

		w.buf = append(w.buf, p[:i]...)
		w.done = true
		p = p[i+1:]

		var line ScpFarLine
		if json.Unmarshal(w.buf, &line) == nil && line.Version != "" {
			w.line = &line
		}
	}

	if w.line == nil || w.out == nil || len(p) == 0 {
		return n, nil
	}

	if _, err := w.out.Write(p); err != nil {
		return 0, err
	}

	return n, nil
}
