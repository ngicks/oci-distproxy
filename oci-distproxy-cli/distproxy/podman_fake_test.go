package distproxy

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakePodmanScript records its arguments, selected variables and the
// registries.conf it gets into files named after $FAKE_PODMAN_OUT, and exits
// with $FAKE_PODMAN_EXIT. With $FAKE_PODMAN_STDIN it copies stdin to stdout.
// With $FAKE_PODMAN_SLEEP it sleeps, records SIGTERM and exits 7 on it, or
// ignores SIGTERM with $FAKE_PODMAN_IGNORE_TERM. With $FAKE_PODMAN_EXEC_SLEEP
// the sleep replaces the script, so SIGTERM ends the process.
//
// It records $CONTAINERS_POLICY_JSON, or <unset>, in $out.policyenv, and a
// copy and the mode of the file it names in $out.policy and $out.policymode.
//
// Each call also counts itself in $out.count and keeps its arguments,
// registries.conf and $CONTAINERS_POLICY_JSON in $out.argv.<n>, $out.conf.<n>
// and $out.policyenv.<n>. Call
// $FAKE_PODMAN_FAIL_CALL exits 9. With $FAKE_PODMAN_WAIT the script creates
// $out.started and waits until $out.release exists.
//
// The script answers the podman info call of the remote check apart from
// the calls above and records it only as one line in $out.info. It prints
// $FAKE_PODMAN_INFO, false by default. The value fail exits 125 with a
// message on stderr, and the value hang sleeps.
const fakePodmanScript = `#!/bin/sh
out="$FAKE_PODMAN_OUT"
if [ "$1" = info ] && [ "$2" = --format ]; then
  echo "$*" >> "$out.info"
  case "${FAKE_PODMAN_INFO:-false}" in
    fail) echo "Error: unable to connect to Podman socket" >&2; exit 125 ;;
    hang) exec sleep 5 ;;
    *) printf '%s\n' "${FAKE_PODMAN_INFO:-false}"; exit 0 ;;
  esac
fi
n=$(( $(cat "$out.count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$out.count"
printf '%s\0' "$@" > "$out.argv"
printf '%s\0' "$@" > "$out.argv.$n"
cp "$CONTAINERS_REGISTRIES_CONF" "$out.conf.$n"
echo "${CONTAINERS_POLICY_JSON-<unset>}" > "$out.policyenv"
echo "${CONTAINERS_POLICY_JSON-<unset>}" > "$out.policyenv.$n"
if [ -f "${CONTAINERS_POLICY_JSON-}" ]; then
  cp "$CONTAINERS_POLICY_JSON" "$out.policy"
  ls -l "$CONTAINERS_POLICY_JSON" | cut -c1-10 > "$out.policymode"
fi
{
  echo "conf=$CONTAINERS_REGISTRIES_CONF"
  echo "override=${CONTAINERS_REGISTRIES_CONF_OVERRIDE-<unset>}"
  echo "other=${FAKE_PODMAN_OTHER-<unset>}"
  ls -ld "$(dirname "$CONTAINERS_REGISTRIES_CONF")" | cut -c1-10
  ls -l "$CONTAINERS_REGISTRIES_CONF" | cut -c1-10
} > "$out.env"
cp "$CONTAINERS_REGISTRIES_CONF" "$out.conf"
if [ -n "$FAKE_PODMAN_STDIN" ]; then cat; fi
if [ -n "$FAKE_PODMAN_WAIT" ]; then
  : > "$out.started"
  while [ ! -e "$out.release" ]; do sleep 0.05; done
fi
if [ "$n" = "$FAKE_PODMAN_FAIL_CALL" ]; then exit 9; fi
if [ -n "$FAKE_PODMAN_EXEC_SLEEP" ]; then
  : > "$out.started"
  exec sleep "$FAKE_PODMAN_EXEC_SLEEP"
fi
if [ -n "$FAKE_PODMAN_SLEEP" ]; then
  if [ -n "$FAKE_PODMAN_IGNORE_TERM" ]; then
    trap 'echo TERM >> "$out.signal"' TERM
  else
    trap 'echo TERM >> "$out.signal"; kill $pid 2>/dev/null; exit 7' TERM
  fi
  sleep "$FAKE_PODMAN_SLEEP" </dev/null >/dev/null 2>&1 &
  pid=$!
  : > "$out.started"
  while kill -0 $pid 2>/dev/null; do wait $pid; done
fi
exit "${FAKE_PODMAN_EXIT:-0}"
`

// fakePodman writes the fake podman into a new directory and points
// FAKE_PODMAN_OUT at a file prefix next to it. It returns the executable and
// the prefix.
func fakePodman(t *testing.T) (bin, out string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the fake podman is a shell script")
	}

	dir := t.TempDir()
	bin = filepath.Join(dir, "podman")

	if err := os.WriteFile(bin, []byte(fakePodmanScript), 0o755); err != nil {
		t.Fatal(err)
	}

	out = filepath.Join(dir, "record")
	t.Setenv("FAKE_PODMAN_OUT", out)

	return bin, out
}

// fakeRecord reads one record file of the fake podman.
func fakeRecord(t *testing.T, out, kind string) string {
	t.Helper()

	b, err := os.ReadFile(out + "." + kind)
	if err != nil {
		t.Fatalf("record %s of the fake podman: %v", kind, err)
	}

	return string(b)
}

// fakeArgv decodes the NUL-separated arguments the fake podman recorded.
func fakeArgv(t *testing.T, out string) []string {
	t.Helper()

	return fakeArgvOf(t, out, "argv")
}

// fakeArgvOf decodes the NUL-separated arguments of record kind.
func fakeArgvOf(t *testing.T, out, kind string) []string {
	t.Helper()

	return strings.Split(strings.TrimSuffix(fakeRecord(t, out, kind), "\x00"), "\x00")
}

// fakeCalls returns how often the fake podman ran.
func fakeCalls(t *testing.T, out string) int {
	t.Helper()

	b, err := os.ReadFile(out + ".count")
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}

	if err != nil {
		t.Fatal(err)
	}

	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}

	return n
}

// whileFakeRuns runs f with the session address once the fake podman of
// FAKE_PODMAN_WAIT started, then releases the fake podman. Call it before
// the run, and read the result after the run returned.
func whileFakeRuns(t *testing.T, out string, f func(addr string) string) <-chan string {
	t.Helper()
	t.Setenv("FAKE_PODMAN_WAIT", "1")

	result := make(chan string, 1)

	go func() {
		defer func() { _ = os.WriteFile(out+".release", nil, 0o644) }()

		if !waitForFile(out + ".started") {
			result <- "the fake podman did not start"
			return
		}

		conf, err := os.ReadFile(out + ".conf.1")
		if err != nil {
			result <- err.Error()
			return
		}

		m := sessionAddrRegexp.FindStringSubmatch(string(conf))
		if m == nil {
			result <- "registries.conf names no session address"
			return
		}

		result <- f(m[1])
	}()

	return result
}

var sessionAddrRegexp = regexp.MustCompile(
	`\[\[registry\]\]\nlocation = "([^"/]+)"\ninsecure = true\n`,
)

// confAddr returns the session address the registries.conf text names.
func confAddr(t *testing.T, conf string) string {
	t.Helper()

	m := sessionAddrRegexp.FindStringSubmatch(conf)
	if m == nil {
		t.Fatalf("registries.conf names no session address:\n%s", conf)
	}

	return m[1]
}

// waitForFile waits up to 15 seconds until name exists and reports whether
// it does. It takes no testing.T, so it runs in any goroutine.
func waitForFile(name string) bool {
	deadline := time.Now().Add(15 * time.Second)

	for time.Now().Before(deadline) {
		if _, err := os.Stat(name); err == nil {
			return true
		}

		time.Sleep(10 * time.Millisecond)
	}

	return false
}

// podmanTempDirs lists the directories of registries.conf left in dir.
func podmanTempDirs(t *testing.T, dir string) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(dir, podmanTempPattern))
	if err != nil {
		t.Fatal(err)
	}

	return matches
}

// multiHostStore returns a flat store directory with repositories below
// docker.io, ghcr.io, localhost and one without a registry host.
func multiHostStore(t *testing.T) string {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Store.Layout = "flat"

	sess := startTestSession(t, cfg, SessionOption{})

	for _, repo := range []string{
		"docker.io/library/ubuntu", "ghcr.io/a/b", "localhost/c", "library/plain",
	} {
		resp, body := pushImage(t, "http://"+sess.Addr(), repo, "v1")
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("PUT manifest %s: status %d, body %s", repo, resp.StatusCode, body)
		}
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	return cfg.Store.Dir
}
