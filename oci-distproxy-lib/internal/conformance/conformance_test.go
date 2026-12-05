//go:build conformance

package conformance_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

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

	for _, kind := range storeKinds {
		t.Run(kind.name, func(t *testing.T) {
			for _, layout := range kind.layouts {
				t.Run(string(layout), func(t *testing.T) {
					for _, c := range categories {
						t.Run(c.name, func(t *testing.T) {
							runCategory(t, bin, kind.open(t), layout, c.env)
						})
					}
				})
			}
		})
	}
}

func runCategory(
	t *testing.T,
	bin string,
	inner storagedriver.StorageDriver,
	layout exportlayout.Layout,
	enableEnv string,
) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	driver, _, err := exportlayout.New(ctx, inner, layout)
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
