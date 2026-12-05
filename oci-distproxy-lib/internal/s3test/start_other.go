//go:build !linux

package s3test

func launch(func(format string, args ...any)) (*process, error) {
	return nil, skipError("s3test: versitygw runs only on Linux: stopping the child of go run" +
		" needs a process group, and the backend check needs user xattrs")
}
