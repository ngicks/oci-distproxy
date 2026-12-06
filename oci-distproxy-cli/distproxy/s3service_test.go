//go:build linux

package distproxy

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	// versitygwPackage runs with "go run" outside this module, so that no
	// versitygw code enters the go.mod of the cli.
	versitygwPackage = "github.com/versity/versitygw/cmd/versitygw@v1.11.0"
	// s3HealthPath matches the health path of the s3test package of the
	// library, so one /proc scan finds the orphans of both harnesses.
	s3HealthPath = "/s3test-health"
)

// s3Service is a running versitygw with a posix backend.
type s3Service struct {
	endpoint  string
	accessKey string
	secretKey string
	// dir is the root of the backend. The object key k of bucket b is the
	// file dir/b/k.
	dir string
}

// startS3Service runs versitygw for the test and stops it in t.Cleanup.
//
// It skips the test in short mode and when "go run" cannot build versitygw.
// A build without network access fails, for example. A versitygw that was
// built and then fails to serve fails the test. A broken harness then does
// not pass as a skip. A failure on the sidecar backend still skips, as in
// the s3test package of the library. The sidecar backend stands in for a
// file system without user xattrs and may not work everywhere.
func startS3Service(t *testing.T) *s3Service {
	t.Helper()

	if testing.Short() {
		t.Skip("S3 tests run versitygw and skip in short mode")
	}

	if err := preflightVersitygw(t.Context(), t.TempDir()); err != nil {
		t.Skipf("cannot run versitygw: %v", err)
	}

	root := t.TempDir()
	svc := &s3Service{
		accessKey: "distproxytest",
		secretKey: rand.Text(),
		dir:       filepath.Join(root, "data"),
	}

	if err := os.Mkdir(svc.dir, 0o755); err != nil {
		t.Fatal(err)
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(freePort(t)))
	svc.endpoint = "http://" + addr

	args := []string{
		"run",
		versitygwPackage,
		"--port",
		addr,
		"--quiet",
		"--health",
		s3HealthPath,
		"posix",
	}

	failf := t.Fatalf

	// versitygw keeps object metadata in extended attributes, which some
	// file systems lack.
	if err := syscall.Setxattr(svc.dir, "user.distproxytest", []byte("1"), 0); err == nil {
		_ = syscall.Removexattr(svc.dir, "user.distproxytest")
	} else {
		failf = t.Skipf

		sidecar := filepath.Join(root, "meta")
		if err := os.Mkdir(sidecar, 0o755); err != nil {
			t.Fatal(err)
		}

		args = append(args, "--sidecar", sidecar)
	}

	logFile, err := os.Create(filepath.Join(root, "versitygw.log"))
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", append(args, svc.dir)...)
	cmd.Dir = root

	cmd.Env = append(s3ChildEnv(),
		"ROOT_ACCESS_KEY_ID="+svc.accessKey,
		"ROOT_SECRET_ACCESS_KEY="+svc.secretKey,
		"VGW_REGION=us-east-1",
	)
	// A file instead of a pipe keeps Wait from blocking on versitygw, which
	// "go run" starts as its own child and which holds the write end.
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()

		t.Fatalf("start versitygw: %v", err)
	}

	exited := make(chan error, 1)

	go func() { exited <- cmd.Wait() }()

	t.Cleanup(func() {
		// Signals go to the whole group, because stopping "go run" alone
		// would orphan versitygw.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)

		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)

			<-exited
		}

		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = logFile.Close()
	})

	if err := waitHealthy(svc.endpoint+s3HealthPath, exited); err != nil {
		log, _ := os.ReadFile(logFile.Name())
		failf("versitygw at %s: %v\n%s", addr, err, log)
	}

	return svc
}

// newBucket creates the bucket name in the backend directory, which
// versitygw serves as a bucket.
func (s *s3Service) newBucket(t *testing.T, name string) {
	t.Helper()

	if err := os.Mkdir(filepath.Join(s.dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

// config returns the s3 section for bucket and prefix on the service.
func (s *s3Service) config(bucket, prefix string) S3Config {
	return S3Config{
		Bucket:    bucket,
		Prefix:    prefix,
		Region:    "us-east-1",
		Endpoint:  s.endpoint,
		PathStyle: true,
	}
}

// useCredentials hands the credentials of the service to the default chain
// of the AWS SDK through the environment, and keeps the chain from reading
// the credentials of the developer or of an instance role.
func (s *s3Service) useCredentials(t *testing.T, accessKey, secretKey string) {
	t.Helper()

	for k, v := range map[string]string{
		"AWS_ACCESS_KEY_ID":           accessKey,
		"AWS_SECRET_ACCESS_KEY":       secretKey,
		"AWS_SESSION_TOKEN":           "",
		"AWS_PROFILE":                 "",
		"AWS_SHARED_CREDENTIALS_FILE": filepath.Join(s.dir, "absent", "credentials"),
		"AWS_CONFIG_FILE":             filepath.Join(s.dir, "absent", "config"),
		"AWS_EC2_METADATA_DISABLED":   "true",
	} {
		t.Setenv(k, v)
	}
}

func freePort(t *testing.T) int {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	return l.Addr().(*net.TCPAddr).Port
}

// preflightVersitygw runs versitygw with --version. The first "go run"
// downloads and builds versitygw. That takes minutes without a build cache.
// Later runs hit the cache.
func preflightVersitygw(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", "run", versitygwPackage, "--version")
	cmd.Dir = dir
	cmd.Env = s3ChildEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Cancel stops the whole group, because "go run" starts versitygw as its
	// own child.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go run %s --version: %w\n%s", versitygwPackage, err, out)
	}

	return nil
}

// waitHealthy polls healthUrl. versitygw is built by then, so it answers
// within seconds.
func waitHealthy(healthUrl string, exited <-chan error) error {
	client := &http.Client{Timeout: time.Second}
	deadline := time.After(30 * time.Second)

	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case err := <-exited:
			return fmt.Errorf("exited before it answered: %v", err)
		case <-deadline:
			return fmt.Errorf("no answer on %s", healthUrl)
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

// s3ChildEnv drops the variables that would configure versitygw or change
// how "go run" resolves the package. GOWORK=off keeps the go.work of the
// repository from applying to "go run pkg@version".
func s3ChildEnv() []string {
	env := []string{"GOWORK=off"}

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")

		switch {
		case strings.HasPrefix(name, "AWS_"),
			strings.HasPrefix(name, "VGW_"),
			strings.HasPrefix(name, "ROOT_"),
			name == "GOFLAGS", name == "GOWORK":
			continue
		}

		env = append(env, kv)
	}

	return env
}
