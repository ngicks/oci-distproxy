package distproxy

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionLayouts(t *testing.T) {
	for _, layout := range layouts {
		t.Run(string(layout), func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
			cfg.Store.Layout = string(layout)

			sess := startTestSession(t, cfg, SessionOption{})

			host, _, err := net.SplitHostPort(sess.Addr())
			if err != nil || host != "127.0.0.1" {
				t.Errorf("Addr() = %q, want 127.0.0.1:<port>", sess.Addr())
			}

			baseUrl := "http://" + sess.Addr()

			resp, body := send(t, http.MethodGet, baseUrl+"/v2/", "", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /v2/: status %d, body %s", resp.StatusCode, body)
			}

			resp, body = pushImage(t, baseUrl, testRepo, "v1")
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("PUT manifest: status %d, body %s", resp.StatusCode, body)
			}

			rec := httptest.NewRecorder()
			sess.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(
				t.Context(), http.MethodGet, "/v2/_catalog", nil,
			))

			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"`+testRepo+`"`) {
				t.Errorf("GET /v2/_catalog in process: status %d, body %s", rec.Code, rec.Body)
			}

			if err := sess.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}

			assertRefused(t, sess.Addr())
		})
	}
}

func TestSessionIgnoresServeAddr(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()
	cfg.Serve.Addr = "0.0.0.0:-1"

	sess := startTestSession(t, cfg, SessionOption{})

	if !strings.HasPrefix(sess.Addr(), "127.0.0.1:") {
		t.Errorf("Addr() = %q, want 127.0.0.1:<port>", sess.Addr())
	}
}

func TestSessionReadOnly(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "store")

	cfg := DefaultConfig()
	cfg.Store.Dir = missing

	if sess, err := StartSession(testDeadline(t), cfg, SessionOption{ReadOnly: true}); err == nil {
		t.Error("StartSession read-only on a missing directory = nil, want an error")

		_ = sess.Close()
	}

	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat store directory: %v, want %v", err, fs.ErrNotExist)
	}

	cfg.Store.Dir = t.TempDir()

	for name, opt := range map[string]SessionOption{
		"option": {ReadOnly: true},
		"config": {},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := cfg
			cfg.Serve.ReadOnly = name == "config"

			sess := startTestSession(t, cfg, opt)

			resp, body := send(
				t,
				http.MethodPost,
				"http://"+sess.Addr()+"/v2/"+testRepo+"/blobs/uploads/",
				"",
				nil,
			)
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("POST upload: status %d, body %s", resp.StatusCode, body)
			}
		})
	}
}

func TestSessionCloseTwice(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Store.Dir = t.TempDir()

	sess, err := StartSession(t.Context(), cfg, SessionOption{})
	if err != nil {
		t.Fatal(err)
	}

	for i := range 2 {
		if err := sess.Close(); err != nil {
			t.Errorf("Close #%d: %v", i+1, err)
		}
	}
}

func TestSessionContextCancel(t *testing.T) {
	tmp := isolateTempDir(t)
	files := newWritableFileServer(t)

	cfg := DefaultConfig()
	cfg.Store.Url = files.URL + "/"
	cfg.Store.Layout = "flat"
	cfg.Store.UrlWrite = true

	ctx, cancel := context.WithCancel(t.Context())

	sess, err := StartSession(ctx, cfg, SessionOption{})
	if err != nil {
		t.Fatal(err)
	}

	cancel()

	deadline := time.Now().Add(15 * time.Second)
	for !refused(sess.Addr()) {
		if time.Now().After(deadline) {
			t.Fatal("the server still accepts connections after ctx ended")
		}

		time.Sleep(10 * time.Millisecond)
	}

	// The stage directory belongs to the store, which only Close releases.
	if stages := stageDirsIn(t, tmp); len(stages) != 1 {
		t.Errorf("stage directories after ctx ended: %v, want one", stages)
	}

	if err := sess.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}

	if stages := stageDirsIn(t, tmp); len(stages) != 0 {
		t.Errorf("stage directories after Close: %v, want none", stages)
	}
}

func TestSessionCloseReleasesTar(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc/self/fd to count open files")
	}

	archive := tarStore(t, pushedStore(t, "flat"), "./")

	cfg := DefaultConfig()
	cfg.Store.Tar = archive
	cfg.Store.Layout = "flat"

	sess, err := StartSession(t.Context(), cfg, SessionOption{})
	if err != nil {
		t.Fatal(err)
	}

	if n := openCount(t, archive); n != 1 {
		t.Errorf("open handles of the tar file while serving: %d, want 1", n)
	}

	if err := sess.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}

	if n := openCount(t, archive); n != 0 {
		t.Errorf("open handles of the tar file after Close: %d, want 0", n)
	}
}

// startTestSession starts a session that the test cleanup closes.
func startTestSession(t *testing.T, cfg Config, opt SessionOption) *Session {
	t.Helper()

	sess, err := StartSession(t.Context(), cfg, opt)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	t.Cleanup(func() { _ = sess.Close() })

	return sess
}

func assertRefused(t *testing.T, addr string) {
	t.Helper()

	if !refused(addr) {
		t.Errorf("%s accepts connections after Close", addr)
	}
}

func refused(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return true
	}

	_ = conn.Close()

	return false
}

// openCount counts the file descriptors of this process that refer to name.
func openCount(t *testing.T, name string) int {
	t.Helper()

	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}

	n := 0

	for _, e := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err == nil && target == name {
			n++
		}
	}

	return n
}
