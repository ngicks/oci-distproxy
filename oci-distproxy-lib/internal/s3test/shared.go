package s3test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// Shared starts one Service on first use and hands it to every test that
// asks, until Close stops it. Each versitygw costs seconds to start and
// some hundred megabytes of memory, so a package keeps one in a package
// variable and calls Close from TestMain after m.Run.
//
// The zero value is ready to use. Tests share the service, so each test
// works in its own bucket or prefix.
type Shared struct {
	once sync.Once
	p    *process
	err  error
	logs []string
}

// Get returns the shared service and starts it on the first call.
//
// Get skips the test in short mode, and every test of the package when
// versitygw cannot be started by either way. A failed start fails every
// test that calls Get.
func (s *Shared) Get(t testing.TB) *Service {
	t.Helper()

	if testing.Short() {
		t.Skip(shortSkip)
	}

	first := false

	s.once.Do(func() {
		first = true

		s.p, s.err = launch(func(format string, args ...any) {
			s.logs = append(s.logs, fmt.Sprintf(format, args...))
		})
	})

	// The start logs go to the first test only, because the others would
	// repeat them for every test.
	if first && len(s.logs) > 0 {
		t.Log(strings.Join(s.logs, "\n"))
	}

	if s.err != nil {
		failOrSkip(t, s.err)
	}

	return s.p.svc
}

// Close stops the service if Get started it.
func (s *Shared) Close() error {
	if s.p == nil {
		return nil
	}

	return s.p.stop()
}
