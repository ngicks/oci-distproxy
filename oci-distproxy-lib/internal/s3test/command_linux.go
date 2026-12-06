package s3test

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	versitygwPackage = "github.com/versity/versitygw/cmd/versitygw@v1.11.0"

	// preflightTimeout covers the first "go run", which downloads and
	// builds versitygw.
	preflightTimeout = 5 * time.Minute
)

// versitygwCommand returns the program and leading arguments that run
// versitygw, checked by running it with --version.
func versitygwCommand(logf func(format string, args ...any), dir string) ([]string, error) {
	goRun := []string{"go", "run", versitygwPackage}

	began := time.Now()

	goRunErr := preflight(dir, goRun)
	if goRunErr == nil {
		logf(
			"s3test: go run %s ready in %v",
			versitygwPackage,
			time.Since(began).Round(time.Millisecond),
		)

		return goRun, nil
	}

	bin, err := exec.LookPath("versitygw")
	if err != nil {
		return nil, skipError(fmt.Sprintf(
			"s3test: cannot run versitygw: go run %s: %v; and no versitygw in PATH: %v",
			versitygwPackage, goRunErr, err))
	}

	if err := preflight(dir, []string{bin}); err != nil {
		return nil, skipError(fmt.Sprintf("s3test: cannot run versitygw: go run %s: %v; and %s: %v",
			versitygwPackage, goRunErr, bin, err))
	}

	logf("s3test: go run %s failed, using %s: %v", versitygwPackage, bin, goRunErr)

	return []string{bin}, nil
}

func preflight(dir string, prog []string) error {
	args := slices.Concat(prog[1:], []string{"--version"})

	cmd := exec.Command(prog[0], args...)
	cmd.Dir = dir
	cmd.Env = childEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var out strings.Builder

	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := cmd.Start(); err != nil {
		return err
	}

	exited := make(chan error, 1)

	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		if err != nil {
			return fmt.Errorf("%w\n%s", err, out.String())
		}

		return nil
	case <-time.After(preflightTimeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)

		<-exited

		return fmt.Errorf("no exit within %v\n%s", preflightTimeout, out.String())
	}
}

// childEnv drops the variables that would configure versitygw or change how
// "go run" resolves the package, and keeps the rest, such as PATH, HOME and
// the Go caches.
//
// "go run pkg@version" ignores the current module. GOWORK=off keeps a
// go.work from applying, and an inherited GOFLAGS such as -mod=vendor would
// break the build.
func childEnv() []string {
	env := []string{"GOWORK=off"}

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")

		switch {
		case strings.HasPrefix(name, "AWS_"),
			strings.HasPrefix(name, "VGW_"),
			strings.HasPrefix(name, "ROOT_"),
			name == "LOGFILE", name == "GOFLAGS", name == "GOWORK":
			continue
		}

		env = append(env, kv)
	}

	return env
}
