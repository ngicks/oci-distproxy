package distproxy

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// podmanRemoteReason explains why the wrapper refuses a remote podman and
// what the user can do about it.
const podmanRemoteReason = "the podman service does not read the registries.conf " +
	"that the wrapper generates, so image refs would reach the real registries: " +
	"run the wrapper on the machine of the podman service, or unset CONTAINER_HOST " +
	"and CONTAINER_CONNECTION, drop --remote, --url and --connection, and turn off " +
	"remote in containers.conf"

const (
	// podmanInfoTimeout bounds the podman info call of checkPodmanLocal. A
	// remote podman that does not answer would otherwise stall the wrapper.
	podmanInfoTimeout = 30 * time.Second
	// podmanInfoOutputLimit bounds the output of podman info that an error
	// quotes.
	podmanInfoOutputLimit = 1024
)

// checkPodmanLocal asks bin whether it runs as a remote client, and refuses
// anything but a clear answer of a local podman. The wrapper guarantees that
// no real registry is contacted only when podman reads the generated
// registries.conf, so an unclear answer counts as a refusal.
//
// podman info runs with the environment of this process, as the wrapped
// podman does. The registries.conf of the wrapped podman does not change
// whether podman is remote.
func checkPodmanLocal(ctx context.Context, bin string, timeout time.Duration) error {
	infoCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout := &tailBuffer{limit: podmanInfoOutputLimit}
	stderr := &tailBuffer{limit: podmanInfoOutputLimit}

	cmd := exec.CommandContext(infoCtx, bin, "info", "--format", "{{.Host.ServiceIsRemote}}")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = podmanWaitDelay

	err := cmd.Run()

	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("podman: %s info: %w", bin, context.Cause(ctx))
	case infoCtx.Err() != nil:
		return fmt.Errorf(
			"podman: cannot confirm that podman runs locally: %s info did not answer within %s",
			bin, timeout,
		)
	case err != nil:
		return fmt.Errorf(
			"podman: cannot confirm that podman runs locally: %s info: %w: %s",
			bin, err, strings.TrimSpace(stderr.String()),
		)
	}

	switch answer := strings.TrimSpace(stdout.String()); answer {
	case "false":
		return nil
	case "true":
		return fmt.Errorf("podman: %s runs as a remote client: %s", bin, podmanRemoteReason)
	default:
		return fmt.Errorf(
			"podman: cannot confirm that podman runs locally: %s info printed %q, want true or false",
			bin,
			answer,
		)
	}
}

// checkRemoteArgs refuses podman arguments whose leading global options make
// podman a remote client. podman info runs without them and cannot see them.
//
// podman 6 accepts its global options only before the subcommand: podman
// pull --remote fails with an unknown flag. The scan therefore stops at the
// first token that is no option, or at --. A token after the subcommand
// belongs to the subcommand or to a container, such as run --rm img --remote.
// The pull and push forms of the wrapper put pull or push first, so their
// options never reach this position.
//
// The scan refuses an option it does not know, because it cannot tell
// whether the next token is the value of that option or the subcommand. It
// also refuses --remote=false, which is rare and costs nothing to drop.
func checkRemoteArgs(args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]

		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			return nil
		}

		if !strings.HasPrefix(arg, "--") {
			// A short option may stand in a cluster such as -rv. -c and -H
			// take a value, and the value may follow in the same token.
			cluster := arg[1:]
			if strings.ContainsAny(cluster, "rcH") {
				return remoteArgError(arg)
			}

			if strings.Trim(cluster, "hv") != "" {
				return unknownGlobalOptionError(arg)
			}

			continue
		}

		name, _, hasValue := strings.Cut(arg, "=")

		switch podmanGlobalOptions[name] {
		case globalRemote:
			return remoteArgError(arg)
		case globalValue:
			if !hasValue {
				i++
			}
		case globalFlag:
		default:
			return unknownGlobalOptionError(arg)
		}
	}

	return nil
}

type globalOptionKind int

const (
	// globalFlag takes no value. The zero value stands for an option that
	// podmanGlobalOptions does not list.
	globalFlag globalOptionKind = iota + 1
	// globalValue takes a value, as --opt value or --opt=value.
	globalValue
	// globalRemote selects a remote podman service.
	globalRemote
)

// podmanGlobalOptions are the long global options of podman 6.1, listed by
// podman --help. --host, --context, --cpu-profile, --memory-profile,
// --default-mounts-file, --max-workers, --registries-conf, --pull-option,
// --trace and --noout are hidden from the help. --host is an alias of --url,
// and --context names a connection as --connection does.
var podmanGlobalOptions = map[string]globalOptionKind{
	"--remote":     globalRemote,
	"--url":        globalRemote,
	"--host":       globalRemote,
	"--connection": globalRemote,
	"--context":    globalRemote,

	"--help":            globalFlag,
	"--syslog":          globalFlag,
	"--transient-store": globalFlag,
	"--version":         globalFlag,
	"--trace":           globalFlag,
	"--noout":           globalFlag,

	"--cdi-spec-dir":        globalValue,
	"--cgroup-manager":      globalValue,
	"--config":              globalValue,
	"--conmon":              globalValue,
	"--events-backend":      globalValue,
	"--hooks-dir":           globalValue,
	"--identity":            globalValue,
	"--imagestore":          globalValue,
	"--log-level":           globalValue,
	"--module":              globalValue,
	"--network-config-dir":  globalValue,
	"--out":                 globalValue,
	"--root":                globalValue,
	"--runroot":             globalValue,
	"--runtime":             globalValue,
	"--runtime-flag":        globalValue,
	"--ssh":                 globalValue,
	"--storage-driver":      globalValue,
	"--storage-opt":         globalValue,
	"--tls-ca":              globalValue,
	"--tls-cert":            globalValue,
	"--tls-details":         globalValue,
	"--tls-key":             globalValue,
	"--tmpdir":              globalValue,
	"--volumepath":          globalValue,
	"--cpu-profile":         globalValue,
	"--memory-profile":      globalValue,
	"--default-mounts-file": globalValue,
	"--max-workers":         globalValue,
	"--registries-conf":     globalValue,
	"--pull-option":         globalValue,
}

func remoteArgError(arg string) error {
	return fmt.Errorf(
		"podman: podman option %q makes podman run as a remote client: %s",
		arg, podmanRemoteReason,
	)
}

func unknownGlobalOptionError(arg string) error {
	return fmt.Errorf(
		"podman: unknown podman option %q before the podman command: "+
			"the wrapper cannot tell whether the option makes podman run as a remote client: "+
			"drop the option",
		arg,
	)
}

// tailBuffer keeps the last limit bytes written to it, so the output of a
// broken podman cannot grow without bound.
type tailBuffer struct {
	limit int
	buf   bytes.Buffer
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)

	if len(p) >= b.limit {
		b.buf.Reset()
		p = p[len(p)-b.limit:]
	} else if over := b.buf.Len() + len(p) - b.limit; over > 0 {
		b.buf.Next(over)
	}

	b.buf.Write(p)

	return n, nil
}

func (b *tailBuffer) String() string {
	return b.buf.String()
}
