//go:build conformance

package conformance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

const (
	suiteModule = "github.com/opencontainers/distribution-spec/conformance"
	// suiteVersion is the commit tagged v1.1.1 in opencontainers/distribution-spec.
	suiteVersion = "v0.0.0-20250123160558-a139cc423184"
)

// Each category runs in its own suite process against its own empty store,
// so one category's result does not depend on another's leftovers.
var categories = []category{
	{"pull", "OCI_TEST_PULL"},
	{"push", "OCI_TEST_PUSH"},
	{"content-discovery", "OCI_TEST_CONTENT_DISCOVERY"},
	{"content-management", "OCI_TEST_CONTENT_MANAGEMENT"},
}

// Every layout runs every category on its own stores.
var layouts = []exportlayout.Layout{
	exportlayout.Registry,
	exportlayout.ModifiedOci,
	exportlayout.Flat,
}

// disabledSkipMarker is part of the skip message the suite gives every spec
// of a category its environment did not enable.
const disabledSkipMarker = "check your environment variable settings"

type category struct {
	name string
	// env is the suite variable that enables the category.
	env string
}

func TestConformance(t *testing.T) {
	bin := suiteBinary(t)

	for _, layout := range layouts {
		t.Run(string(layout), func(t *testing.T) {
			for _, c := range categories {
				t.Run(c.name, func(t *testing.T) {
					runCategory(t, bin, layout, c.env)
				})
			}
		})
	}
}

func runCategory(t *testing.T, bin string, layout exportlayout.Layout, enableEnv string) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	fsys, err := osfs.NewFs(t.TempDir())
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	driver, _, err := exportlayout.New(ctx, vrootdriver.New(vroot.Widen(fsys)), layout)
	if err != nil {
		t.Fatalf("exportlayout.New: %v", err)
	}

	store := registrylayout.New(driver)

	running, err := server.Start(
		ctx,
		// WriteOnce stays off so the suite checks the registry in its default
		// mode. The suite pushes each tag of a fresh store with one manifest
		// only, so it passes with WriteOnce on as well.
		server.Config{Driver: driver, Index: store, Manifests: store, WriteOnce: false},
		"127.0.0.1:0",
	)
	if err != nil {
		t.Fatalf("server.Start: %v", err)
	}

	defer func() {
		cancel()

		if err := running.Wait(); err != nil {
			t.Errorf("server Wait: %v", err)
		}
	}()

	reportDir := t.TempDir()

	env := []string{
		"OCI_ROOT_URL=http://" + running.Addr().String(),
		"OCI_NAMESPACE=conformance/test",
		"OCI_CROSSMOUNT_NAMESPACE=conformance/other",
		// The registry mounts a blob only when the request names the source
		// repository, so the suite checks for 202 on a mount without from.
		"OCI_AUTOMATIC_CROSSMOUNT=0",
		"OCI_DELETE_MANIFEST_BEFORE_BLOBS=1",
		"OCI_HIDE_SKIPPED_WORKFLOWS=0",
		"OCI_DEBUG=0",
		"OCI_REPORT_DIR=" + reportDir,
		enableEnv + "=1",
	}

	cmd := exec.CommandContext(ctx, bin, "-ginkgo.no-color")
	cmd.Dir = reportDir

	cmd.Env = append(environWithout("OCI_"), env...)

	out, runErr := cmd.CombinedOutput()

	report, err := readJunit(filepath.Join(reportDir, "junit.xml"))
	if err != nil {
		t.Logf("suite output:\n%s", out)
		t.Fatalf("read suite report (suite exit: %v): %v", runErr, err)
	}

	logSummary(t, report)
	logWarnings(t, out)

	if runErr != nil && report.failed() == 0 {
		t.Logf("suite output:\n%s", out)
		t.Errorf("suite exited with %v without a failed spec in its report", runErr)
	}
}

func logSummary(t *testing.T, report junitReport) {
	t.Helper()

	var passed, failed, disabled, skipped, other int

	var skippedNames []string

	for _, tc := range report.cases() {
		switch tc.Status {
		case "passed":
			passed++
		case "failed", "panicked", "interrupted", "aborted", "timedout":
			failed++
		case "skipped", "pending":
			// Specs of the categories this run did not enable are skipped
			// with the suite's environment report. Any other skip comes
			// from a condition inside an enabled category and is worth
			// naming.
			if tc.Skipped != nil && strings.Contains(tc.Skipped.Message, disabledSkipMarker) {
				disabled++
			} else {
				skipped++

				skippedNames = append(skippedNames, tc.Name)
			}
		default:
			other++
		}
	}

	t.Logf(
		"specs: %d passed, %d failed, %d skipped, %d in disabled categories, %d other",
		passed, failed, skipped, disabled, other,
	)

	for _, name := range skippedNames {
		t.Logf("SKIPPED %s", name)
	}

	for _, tc := range report.cases() {
		if tc.Failure == nil {
			continue
		}

		// Ginkgo repeats the message in the element text and appends the
		// failure location there.
		detail := strings.TrimSpace(tc.Failure.Text)
		if detail == "" {
			detail = tc.Failure.Message
		}

		t.Errorf("FAILED %s\n%s", tc.Name, detail)
	}
}

// logWarnings logs the WARNING lines the suite prints to stderr, because
// they describe spec-relevant registry behaviour even when every spec passes.
func logWarnings(t *testing.T, out []byte) {
	t.Helper()

	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, "WARNING:") {
			t.Logf("suite %s", strings.TrimSpace(line))
		}
	}
}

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

type junitReport struct {
	Suites []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Cases []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name    string        `xml:"name,attr"`
	Status  string        `xml:"status,attr"`
	Failure *junitFailure `xml:"failure"`
	Skipped *junitSkipped `xml:"skipped"`
}

type junitSkipped struct {
	Message string `xml:"message,attr"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

func (r junitReport) cases() []junitCase {
	var out []junitCase

	for _, s := range r.Suites {
		out = append(out, s.Cases...)
	}

	return out
}

func (r junitReport) failed() int {
	n := 0

	for _, tc := range r.cases() {
		if tc.Failure != nil {
			n++
		}
	}

	return n
}

func readJunit(path string) (junitReport, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return junitReport{}, err
	}

	var report junitReport
	if err := xml.Unmarshal(b, &report); err != nil {
		return junitReport{}, fmt.Errorf("decode %s: %w", path, err)
	}

	if len(report.Suites) == 0 {
		return junitReport{}, errors.New("decode " + path + ": no test suites")
	}

	return report, nil
}
