package cli_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestExit(t *testing.T) {
	failure := errors.New("store directory \"x\": broken")
	printed := "error: " + failure.Error() + "\n"

	for _, tc := range []struct {
		name       string
		err        error
		wantCode   int
		wantStderr string
	}{
		{"plain error", failure, 1, printed},
		{"podman exit code", cli.PodmanExit(3, nil), 3, ""},
		{"wrapper failure", cli.PodmanExit(0, failure), 125, printed},
		{"wrapper failure beats exit code", cli.PodmanExit(3, failure), 125, printed},
		{"skopeo ref failed", cli.SkopeoExit(1, nil), 1, ""},
		{"skopeo wrapper failure", cli.SkopeoExit(0, failure), 125, printed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer

			if code := cli.Exit(&stderr, tc.err); code != tc.wantCode {
				t.Errorf("Exit = %d, want %d", code, tc.wantCode)
			}

			if stderr.String() != tc.wantStderr {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.wantStderr)
			}
		})
	}

	if err := cli.PodmanExit(0, nil); err != nil {
		t.Errorf("PodmanExit(0, nil) = %v, want nil", err)
	}

	if err := cli.SkopeoExit(0, nil); err != nil {
		t.Errorf("SkopeoExit(0, nil) = %v, want nil", err)
	}

	if !errors.Is(cli.PodmanExit(0, failure), failure) {
		t.Error("PodmanExit does not wrap the error of the wrapper")
	}
}
