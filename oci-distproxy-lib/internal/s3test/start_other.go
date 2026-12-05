//go:build !linux

package s3test

import "testing"

func start(t testing.TB) *Service {
	t.Helper()

	t.Skip("s3test: versitygw runs only on Linux: stopping the child of go run needs a process" +
		" group, and the backend check needs user xattrs")

	return nil
}
