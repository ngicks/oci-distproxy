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

func TestSessionNoListen(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Store.Dir = filepath.Join(t.TempDir(), "store")

	sess := startTestSession(t, cfg, SessionOption{NoListen: true})

	if sess.Addr() != "" {
		t.Errorf("Addr() = %q, want no address", sess.Addr())
	}

	c := storeClient{h: sess.Handler(), repo: testRepo}
	for _, blob := range [][]byte{testConfig, testLayer} {
		if err := c.pushBlob(t.Context(), blob); err != nil {
			t.Fatal(err)
		}
	}

	if err := c.pushManifest(t.Context(), mediaTypeImageManifest, testManifest()); err != nil {
		t.Fatal(err)
	}

	sess.wait()

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The store was written and closed: a listening session serves the
	// manifest.
	sess = startTestSession(t, cfg, SessionOption{ReadOnly: true})

	resp, body := send(
		t, http.MethodGet, "http://"+sess.Addr()+"/v2/"+testRepo+"/manifests/"+
			digest(testManifest()), "", nil,
	)
	if resp.StatusCode != http.StatusOK || string(body) != string(testManifest()) {
		t.Errorf("GET manifest: status %d, body %s", resp.StatusCode, body)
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

// TestSessionsOnTwoStores serves two stores at once, as a copy between two
// stores does, and pushes the same repository with other content to each.
func TestSessionsOnTwoStores(t *testing.T) {
	var sessions [2]*Session

	for i, layout := range []string{"registry", "flat"} {
		cfg := DefaultConfig()
		cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
		cfg.Store.Layout = layout

		sessions[i] = startTestSession(t, cfg, SessionOption{})
	}

	if sessions[0].Addr() == sessions[1].Addr() {
		t.Fatalf("both sessions listen on %s", sessions[0].Addr())
	}

	onlySecond := []byte("blob of the second store only")
	tags := [2]string{"first", "second"}

	for i, sess := range sessions {
		baseUrl := "http://" + sess.Addr()

		if i == 1 {
			pushBlob(t, baseUrl, testRepo, onlySecond)
		}

		resp, body := pushImage(t, baseUrl, testRepo, tags[i])
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("session %d: PUT manifest: status %d, body %s", i, resp.StatusCode, body)
		}
	}

	for i, sess := range sessions {
		got, err := repositoryTags(t.Context(), sess.Handler(), testRepo)
		if err != nil {
			t.Fatalf("session %d: tags: %v", i, err)
		}

		if len(got) != 1 || got[0] != tags[i] {
			t.Errorf("session %d: tags = %v, want [%s]", i, got, tags[i])
		}

		resp, _ := send(
			t,
			http.MethodHead,
			"http://"+sess.Addr()+"/v2/"+testRepo+"/blobs/"+digest(onlySecond),
			"",
			nil,
		)

		want := http.StatusNotFound
		if i == 1 {
			want = http.StatusOK
		}

		if resp.StatusCode != want {
			t.Errorf("session %d: HEAD blob of the second store: status %d, want %d",
				i, resp.StatusCode, want)
		}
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
