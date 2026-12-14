package distproxy

import (
	"fmt"
	"io"
	"strings"
)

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
