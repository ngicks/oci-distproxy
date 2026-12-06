//go:build conformance

package conformance_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// suiteBinary returns the compiled conformance suite, building it once per
// suite version, Go toolchain and platform.
//
// The suite consists only of _test.go files in its own module, so it is
// built with go test -c from a copy of its module directory. Building it this
// way keeps the suite and its Ginkgo dependencies out of this module's go.mod.
func suiteBinary(t *testing.T) string {
	t.Helper()

	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		cacheRoot = t.TempDir()
	}

	binDir := filepath.Join(cacheRoot, "oci-distproxy", "conformance",
		fmt.Sprintf("%s-%s-%s-%s", suiteVersion, runtime.Version(), runtime.GOOS, runtime.GOARCH))
	bin := filepath.Join(binDir, "conformance.test")

	if _, err := os.Stat(bin); err == nil {
		t.Logf("conformance suite: using cached %s", bin)
		return bin
	}

	moduleDir := downloadSuite(t)

	srcDir := filepath.Join(t.TempDir(), "conformance")
	if err := copyWritable(moduleDir, srcDir); err != nil {
		t.Fatalf("copy suite module: %v", err)
	}

	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("create suite cache dir: %v", err)
	}

	// Building beside the final name and renaming keeps a concurrent run
	// from executing a half-written binary.
	tmpBin, err := os.CreateTemp(binDir, "conformance.test.*.tmp")
	if err != nil {
		t.Fatalf("create temp suite binary: %v", err)
	}

	_ = tmpBin.Close()

	defer os.Remove(tmpBin.Name())

	build := exec.CommandContext(t.Context(), "go", "test", "-c", "-o", tmpBin.Name(), ".")
	build.Dir = srcDir
	// The copy lives outside any workspace, and its go.sum may lack entries
	// the current toolchain wants.
	build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")

	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build conformance suite: %v\n%s", err, out)
	}

	if err := os.Rename(tmpBin.Name(), bin); err != nil {
		t.Fatalf("install suite binary: %v", err)
	}

	t.Logf("conformance suite: built %s", bin)

	return bin
}

func downloadSuite(t *testing.T) string {
	t.Helper()

	cmd := exec.CommandContext(
		t.Context(),
		"go",
		"mod",
		"download",
		"-json",
		suiteModule+"@"+suiteVersion,
	)

	cmd.Env = append(os.Environ(), "GOWORK=off")

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf(
			"go mod download %s@%s: %v\n%s%s",
			suiteModule,
			suiteVersion,
			err,
			out,
			stderr.Bytes(),
		)
	}

	var info moduleDownload
	if err := json.Unmarshal(out, &info); err != nil {
		t.Fatalf("decode go mod download output: %v\n%s", err, out)
	}

	if info.Error != "" {
		t.Fatalf("go mod download %s@%s: %s", suiteModule, suiteVersion, info.Error)
	}

	if info.Dir == "" {
		t.Fatalf(
			"go mod download %s@%s: no module directory in\n%s",
			suiteModule,
			suiteVersion,
			out,
		)
	}

	return info.Dir
}

type moduleDownload struct {
	Dir   string
	Error string
}

// copyWritable copies the tree at src to dst with owner-writable modes,
// because the module cache is read-only and go test -c writes go.sum.
func copyWritable(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}

		target := filepath.Join(dst, rel)

		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}

		if !d.Type().IsRegular() {
			return fmt.Errorf("copy %s: not a regular file", p)
		}

		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		return os.WriteFile(target, b, 0o644)
	})
}

// environWithout drops the inherited variables with prefix so the caller's
// shell cannot change which suite categories run.
func environWithout(prefix string) []string {
	var env []string

	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, prefix) {
			env = append(env, kv)
		}
	}

	return env
}
