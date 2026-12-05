package registrylayout_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
)

// s3 is one versitygw for every test of the package. One per test would
// cost seconds and memory each. TestMain stops it.
var s3 s3test.Shared

func TestMain(m *testing.M) {
	code := m.Run()

	if err := s3.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)

		code = 1
	}

	os.Exit(code)
}
