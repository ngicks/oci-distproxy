package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

const silentChildEnv = "OCI_DISTPROXY_SERVER_SILENT_CHILD"

func TestServerLogsServerError(t *testing.T) {
	const repo = "docker.io/library/ubuntu"

	logs := &logRecorder{}
	driver := &faultyDriver{StorageDriver: newDriver(t, t.TempDir())}
	baseUrl := startServerWith(t, server.Config{Driver: driver, Logger: logs.logger()})

	registrytest.Push(t, baseUrl, repo, "v1", registrytest.NewImage(t, "log-server-error"))

	driver.failing.Store(true)

	resp, body := registrytest.GetManifest(t, baseUrl, repo, "v1")
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("GET %s:v1: status %d, want 500, body %s", repo, resp.StatusCode, body)
	}

	var found bool

	for _, e := range logs.entries(t) {
		if e["level"] != "ERROR" ||
			e["http.response.status"] != float64(http.StatusInternalServerError) {
			continue
		}

		found = true

		if e["err.code"] != "unknown" ||
			!strings.Contains(fmtAttr(e["err.detail"]), errInjected.Error()) ||
			e["vars.name"] != repo ||
			e["vars.reference"] != "v1" {
			t.Errorf(
				"error entry %v, want err.code unknown, the injected error, and the request vars",
				e,
			)
		}

		for _, key := range []string{"instance.id", "go.version"} {
			if _, ok := e[key]; ok {
				t.Errorf("error entry has %s", key)
			}
		}
	}

	if !found {
		t.Errorf("no error entry for the 500 response in %v", logs.entries(t))
	}
}

func TestServerLogsClientErrorAtDebug(t *testing.T) {
	logs := &logRecorder{}
	baseUrl := startServerWith(
		t,
		server.Config{Driver: newDriver(t, t.TempDir()), Logger: logs.logger()},
	)

	resp, body := registrytest.GetManifest(t, baseUrl, "docker.io/library/missing", "v1")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing: status %d, want 404, body %s", resp.StatusCode, body)
	}

	var found bool

	for _, e := range logs.entries(t) {
		if e["http.response.status"] != float64(http.StatusNotFound) {
			continue
		}

		found = true

		if e["level"] != "DEBUG" || e["err.code"] != "manifest unknown" {
			t.Errorf("404 entry %v, want level DEBUG and err.code manifest unknown", e)
		}
	}

	if !found {
		t.Errorf("no entry for the 404 response in %v", logs.entries(t))
	}
}

func TestServerLoggersPerServer(t *testing.T) {
	repos := []string{"docker.io/library/a", "docker.io/library/b"}
	recorders := make([]*logRecorder, len(repos))
	baseUrls := make([]string, len(repos))

	for i := range repos {
		recorders[i] = &logRecorder{}
		baseUrls[i] = startServerWith(t, server.Config{
			Driver: newDriver(t, t.TempDir()),
			Logger: recorders[i].logger(),
		})
	}

	for i, repo := range repos {
		registrytest.Push(t, baseUrls[i], repo, "v1", registrytest.NewImage(t, repo))
		registrytest.GetManifest(t, baseUrls[i], repo, "missing")
	}

	for i, logs := range recorders {
		entries := logs.entries(t)

		var startup, own int

		for _, e := range entries {
			switch name, _ := e["vars.name"].(string); {
			case e["msg"] == "backend redirection disabled":
				startup++
			case name == repos[i]:
				own++
			case name != "":
				t.Errorf("logger of server %d got an entry of %s: %v", i, name, e)
			}
		}

		if startup != 1 || own == 0 {
			t.Errorf("logger of server %d: %d startup and %d own entries, want 1 and more than 0",
				i, startup, own)
		}
	}
}

// TestServerNilLoggerSilent runs a server in a child process, because the
// logrus standard logger keeps the stderr file it found at start-up, so
// replacing os.Stderr in this process would not catch its output.
func TestServerNilLoggerSilent(t *testing.T) {
	if os.Getenv(silentChildEnv) != "" {
		runSilentChild(t)
		return
	}

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestServerNilLoggerSilent$")

	cmd.Env = append(os.Environ(), silentChildEnv+"=1")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		t.Fatalf("child: %v\nstdout:\n%s\nstderr:\n%s", err, &stdout, &stderr)
	}

	if !strings.Contains(stdout.String(), "PASS") {
		t.Fatalf("child did not pass:\n%s", &stdout)
	}

	if stderr.Len() != 0 {
		t.Errorf("child wrote to stderr:\n%s", &stderr)
	}
}

func runSilentChild(t *testing.T) {
	const repo = "docker.io/library/ubuntu"

	driver := &faultyDriver{StorageDriver: newDriver(t, t.TempDir())}
	baseUrl := startServerWith(t, server.Config{Driver: driver})

	registrytest.Push(t, baseUrl, repo, "v1", registrytest.NewImage(t, "silent"))
	registrytest.GetManifest(t, baseUrl, repo, "missing")

	driver.failing.Store(true)

	if resp, _ := registrytest.GetManifest(
		t,
		baseUrl,
		repo,
		"v1",
	); resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET with a failing driver: status %d, want 500", resp.StatusCode)
	}
}

var errInjected = errors.New("injected storage failure")

// faultyDriver fails every GetContent while failing is set.
type faultyDriver struct {
	storagedriver.StorageDriver

	failing atomic.Bool
}

func (d *faultyDriver) GetContent(ctx context.Context, p string) ([]byte, error) {
	if d.failing.Load() {
		return nil, errInjected
	}

	return d.StorageDriver.GetContent(ctx, p)
}

// logRecorder collects the JSON lines of a slog JSON handler.
type logRecorder struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (r *logRecorder) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(r, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func (r *logRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.buf.Write(p)
}

func (r *logRecorder) entries(t *testing.T) []map[string]any {
	t.Helper()

	r.mu.Lock()
	defer r.mu.Unlock()

	var out []map[string]any

	for line := range bytes.Lines(r.buf.Bytes()) {
		var e map[string]any
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("decode log line %s: %v", line, err)
		}

		out = append(out, e)
	}

	return out
}

func fmtAttr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
