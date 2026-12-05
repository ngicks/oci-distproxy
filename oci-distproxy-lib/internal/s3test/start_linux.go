package s3test

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"
)

const (
	region     = "us-east-1"
	healthPath = "/s3test-health"

	// readyTimeout covers the start of a versitygw that is already built.
	readyTimeout = 30 * time.Second
	// stopTimeout is the time versitygw gets to exit on SIGINT before the
	// whole process group gets SIGKILL.
	stopTimeout = 10 * time.Second
)

func start(t testing.TB) *Service {
	t.Helper()

	root := t.TempDir()

	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatalf("s3test: create backend dir: %v", err)
	}

	mode, metaArgs := metadataMode(t, root, data)
	prog := versitygwCommand(t, root)

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(freePort(t)))

	svc := &Service{
		Endpoint:     "http://" + addr,
		Region:       region,
		AccessKey:    "s3test",
		SecretKey:    rand.Text(),
		Dir:          data,
		MetadataMode: mode,
	}

	logPath := filepath.Join(root, "versitygw.log")

	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("s3test: create log file: %v", err)
	}

	args := slices.Concat(
		prog[1:],
		[]string{"--port", addr, "--quiet", "--health", healthPath, "posix"},
		metaArgs,
		[]string{data},
	)

	cmd := exec.Command(prog[0], args...)
	cmd.Dir = root

	cmd.Env = append(childEnv(),
		"ROOT_ACCESS_KEY_ID="+svc.AccessKey,
		"ROOT_SECRET_ACCESS_KEY="+svc.SecretKey,
		"VGW_REGION="+svc.Region,
	)
	// A file instead of a pipe keeps Wait from blocking on a grandchild
	// that still holds the write end.
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// "go run" starts versitygw as its own child. Signals go to the whole
	// group, because killing only "go run" would orphan the server.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()

		t.Fatalf("s3test: start %s: %v", strings.Join(prog, " "), err)
	}

	exited := make(chan error, 1)

	go func() { exited <- cmd.Wait() }()

	t.Cleanup(func() {
		stop(t, cmd.Process.Pid, exited)

		_ = logFile.Close()
	})

	if err := waitReady(svc.Endpoint+healthPath, exited); err != nil {
		msg := fmt.Sprintf("s3test: versitygw (%s metadata) at %s: %v\n%s",
			mode, addr, err, logTail(logPath))
		if mode == "sidecar" {
			t.Skip(msg)
		}

		t.Fatal(msg)
	}

	t.Logf("s3test: versitygw at %s with %s metadata, started by %s",
		addr, mode, strings.Join(prog, " "))

	svc.client = newClient(t, svc)

	return svc
}

// metadataMode keeps object metadata in extended attributes when the
// backend file system supports them and in a sidecar directory otherwise.
func metadataMode(t testing.TB, root, data string) (string, []string) {
	t.Helper()

	err := syscall.Setxattr(data, "user.s3test", []byte("1"), 0)
	if err == nil {
		_ = syscall.Removexattr(data, "user.s3test")
		return "xattr", nil
	}

	sidecar := filepath.Join(root, "meta")
	if err := os.Mkdir(sidecar, 0o755); err != nil {
		t.Fatalf("s3test: create sidecar dir: %v", err)
	}

	t.Logf("s3test: %s has no user xattrs (%v), using --sidecar", data, err)

	return "sidecar", []string{"--sidecar", sidecar}
}

// freePort returns a port that was free a moment ago. versitygw does not
// report the port it bound, so it gets this one.
func freePort(t testing.TB) int {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("s3test: find a free port: %v", err)
	}

	port := l.Addr().(*net.TCPAddr).Port

	if err := l.Close(); err != nil {
		t.Fatalf("s3test: release port: %v", err)
	}

	return port
}

func waitReady(healthUrl string, exited <-chan error) error {
	client := &http.Client{Timeout: time.Second}
	deadline := time.After(readyTimeout)

	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case err := <-exited:
			return fmt.Errorf("exited before it answered: %v", err)
		case <-deadline:
			return fmt.Errorf("no answer on %s within %v", healthUrl, readyTimeout)
		case <-tick.C:
		}

		resp, err := client.Get(healthUrl)
		if err != nil {
			continue
		}

		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
}

// stop sends SIGINT to the process group, which "go run" ignores while its
// child exits, and SIGKILL after stopTimeout. A final SIGKILL to the group
// catches any member that outlived "go run".
func stop(t testing.TB, pid int, exited <-chan error) {
	t.Helper()

	_ = syscall.Kill(-pid, syscall.SIGINT)

	select {
	case <-exited:
	case <-time.After(stopTimeout):
		t.Logf("s3test: versitygw ignored SIGINT for %v, sending SIGKILL", stopTimeout)

		_ = syscall.Kill(-pid, syscall.SIGKILL)

		<-exited
	}

	if err := syscall.Kill(-pid, syscall.SIGKILL); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("s3test: a process of group %d outlived its leader (kill: %v)", pid, err)
	}
}

func logTail(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(read log: %v)", err)
	}

	const max = 4096
	if len(b) > max {
		b = b[len(b)-max:]
	}

	return string(b)
}

func newClient(t testing.TB, svc *Service) *s3.S3 {
	t.Helper()

	sess, err := session.NewSession(aws.NewConfig().
		WithCredentials(credentials.NewStaticCredentials(svc.AccessKey, svc.SecretKey, "")).
		WithEndpoint(svc.Endpoint).
		WithRegion(svc.Region).
		WithS3ForcePathStyle(true))
	if err != nil {
		t.Fatalf("s3test: new s3 client: %v", err)
	}

	return s3.New(sess)
}
