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

// launch starts versitygw below a new directory in the system temporary
// directory. The returned process removes that directory when it stops.
//
// launch reports a condition that should skip the tests, rather than fail
// them, as a skipError.
func launch(logf func(format string, args ...any)) (p *process, err error) {
	root, err := os.MkdirTemp("", "s3test-")
	if err != nil {
		return nil, fmt.Errorf("s3test: create service dir: %w", err)
	}

	defer func() {
		if p == nil {
			_ = os.RemoveAll(root)
		}
	}()

	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0o755); err != nil {
		return nil, fmt.Errorf("s3test: create backend dir: %w", err)
	}

	mode, metaArgs, err := metadataMode(logf, root, data)
	if err != nil {
		return nil, err
	}

	prog, err := versitygwCommand(logf, root)
	if err != nil {
		return nil, err
	}

	port, err := freePort()
	if err != nil {
		return nil, err
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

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
		return nil, fmt.Errorf("s3test: create log file: %w", err)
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

		return nil, fmt.Errorf("s3test: start %s: %w", strings.Join(prog, " "), err)
	}

	exited := make(chan error, 1)

	go func() { exited <- cmd.Wait() }()

	proc := &process{svc: svc, stop: func() error {
		err := stop(logf, cmd.Process.Pid, exited)

		_ = logFile.Close()

		return errors.Join(err, os.RemoveAll(root))
	}}

	if err := waitReady(svc.Endpoint+healthPath, exited); err != nil {
		msg := fmt.Sprintf("s3test: versitygw (%s metadata) at %s: %v\n%s",
			mode, addr, err, logTail(logPath))

		reason := errors.New(msg)
		if mode == "sidecar" {
			reason = skipError(msg)
		}

		return nil, errors.Join(reason, proc.stop())
	}

	logf("s3test: versitygw at %s with %s metadata, started by %s",
		addr, mode, strings.Join(prog, " "))

	client, err := newClient(svc)
	if err != nil {
		return nil, errors.Join(err, proc.stop())
	}

	svc.client = client

	return proc, nil
}

// metadataMode keeps object metadata in extended attributes when the
// backend file system supports them and in a sidecar directory otherwise.
func metadataMode(
	logf func(format string, args ...any),
	root, data string,
) (string, []string, error) {
	err := syscall.Setxattr(data, "user.s3test", []byte("1"), 0)
	if err == nil {
		_ = syscall.Removexattr(data, "user.s3test")
		return "xattr", nil, nil
	}

	sidecar := filepath.Join(root, "meta")
	if err := os.Mkdir(sidecar, 0o755); err != nil {
		return "", nil, fmt.Errorf("s3test: create sidecar dir: %w", err)
	}

	logf("s3test: %s has no user xattrs (%v), using --sidecar", data, err)

	return "sidecar", []string{"--sidecar", sidecar}, nil
}

// freePort returns a port that was free a moment ago. versitygw does not
// report the port it bound, so it gets this one.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("s3test: find a free port: %w", err)
	}

	port := l.Addr().(*net.TCPAddr).Port

	if err := l.Close(); err != nil {
		return 0, fmt.Errorf("s3test: release port: %w", err)
	}

	return port, nil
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
func stop(logf func(format string, args ...any), pid int, exited <-chan error) error {
	_ = syscall.Kill(-pid, syscall.SIGINT)

	select {
	case <-exited:
	case <-time.After(stopTimeout):
		logf("s3test: versitygw ignored SIGINT for %v, sending SIGKILL", stopTimeout)

		_ = syscall.Kill(-pid, syscall.SIGKILL)

		<-exited
	}

	if err := syscall.Kill(-pid, syscall.SIGKILL); !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("s3test: a process of group %d outlived its leader (kill: %v)", pid, err)
	}

	return nil
}

func logTail(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(read log: %v)", err)
	}

	const limit = 4096
	if len(b) > limit {
		b = b[len(b)-limit:]
	}

	return string(b)
}

func newClient(svc *Service) (*s3.S3, error) {
	sess, err := session.NewSession(aws.NewConfig().
		WithCredentials(credentials.NewStaticCredentials(svc.AccessKey, svc.SecretKey, "")).
		WithEndpoint(svc.Endpoint).
		WithRegion(svc.Region).
		WithS3ForcePathStyle(true))
	if err != nil {
		return nil, fmt.Errorf("s3test: new s3 client: %w", err)
	}

	return s3.New(sess), nil
}
