package s3test

import (
	"bytes"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartPutGetStop(t *testing.T) {
	var endpoint string

	t.Run("service", func(t *testing.T) {
		svc := Start(t)
		endpoint = svc.Endpoint

		bucket := svc.NewBucket(t)
		d := svc.Driver(t, bucket, "pfx")
		content := []byte("hello")

		if err := d.PutContent(t.Context(), "/a/b", content); err != nil {
			t.Fatalf("PutContent: %v", err)
		}

		got, err := d.GetContent(t.Context(), "/a/b")
		if err != nil {
			t.Fatalf("GetContent: %v", err)
		}

		if !bytes.Equal(got, content) {
			t.Errorf("GetContent: got %q, want %q", got, content)
		}

		onDisk, err := os.ReadFile(filepath.Join(svc.Dir, bucket, "pfx", "a", "b"))
		if err != nil {
			t.Fatalf("read the object on the backend: %v", err)
		}

		if !bytes.Equal(onDisk, content) {
			t.Errorf("backend file: got %q, want %q", onDisk, content)
		}
	})

	if endpoint == "" {
		return
	}

	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatalf("parse endpoint: %v", err)
	}

	if conn, err := net.DialTimeout("tcp", u.Host, time.Second); err == nil {
		_ = conn.Close()

		t.Errorf("port %s still accepts connections after cleanup", u.Host)
	}

	if pids := processesWith(t, "--port\x00"+u.Host+"\x00"); len(pids) > 0 {
		t.Errorf("processes with --port %s remain after cleanup: %v", u.Host, pids)
	}
}

// processesWith returns the pids whose NUL-separated command line contains
// needle.
func processesWith(t *testing.T, needle string) []string {
	t.Helper()

	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Skipf("read /proc: %v", err)
	}

	var pids []string

	for _, e := range entries {
		if strings.Trim(e.Name(), "0123456789") != "" {
			continue
		}

		cmdline, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}

		if bytes.Contains(cmdline, []byte(needle)) {
			pids = append(pids, e.Name())
		}
	}

	return pids
}
