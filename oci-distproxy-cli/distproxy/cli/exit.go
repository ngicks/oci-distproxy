package cli

import (
	"errors"
	"fmt"
	"io"
)

// PodmanWrapperFailure is the exit code of the podman command when the
// wrapper itself fails, before or after podman runs. podman uses the same
// code for a failure of podman itself, and its run command keeps 126 and
// 127 for a command in the container that cannot run. Exit code 1 would be
// read as the exit code of a container.
const PodmanWrapperFailure = 125

// ExitCodeError makes the process exit with Code. Exit writes Err when it is
// not nil. A nil Err stands for a child process that already reported its
// failure.
type ExitCodeError struct {
	Code int
	Err  error
}

func (e *ExitCodeError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit code %d", e.Code)
	}

	return e.Err.Error()
}

func (e *ExitCodeError) Unwrap() error {
	return e.Err
}

// PodmanExit turns the result of distproxy.RunPodman into the error of the
// podman command: nil for exit code 0, an ExitCodeError without Err for any
// other exit code of podman, and an ExitCodeError with
// PodmanWrapperFailure for an error of the wrapper.
func PodmanExit(exitCode int, err error) error {
	switch {
	case err != nil:
		return PodmanWrapperError(err)
	case exitCode != 0:
		return &ExitCodeError{Code: exitCode}
	default:
		return nil
	}
}

// PodmanWrapperError marks err as a failure of the podman wrapper itself.
func PodmanWrapperError(err error) error {
	return &ExitCodeError{Code: PodmanWrapperFailure, Err: err}
}

// SkopeoWrapperFailure is the exit code of the skopeo, gpg, oras and store
// hold commands when the wrapper itself fails. It equals
// PodmanWrapperFailure, so every wrapper reports its own failures alike. For
// skopeo copy, gpg sign, gpg verify and oras cp, exit code 1 means that a
// ref failed.
const SkopeoWrapperFailure = PodmanWrapperFailure

// SkopeoExit turns the result of distproxy.SkopeoCopy, distproxy.GpgSign,
// distproxy.GpgVerify, distproxy.OrasCopy, distproxy.OrasRunCommand or
// distproxy.StoreHold into the error of its command: nil for exit code 0, an
// ExitCodeError without Err for any other exit code, because the run or oras
// reported the failure already, and an ExitCodeError with
// SkopeoWrapperFailure for an error of the wrapper. store hold passes the
// exit code 0 with the error of distproxy.StoreHold.
func SkopeoExit(exitCode int, err error) error {
	switch {
	case err != nil:
		return SkopeoWrapperError(err)
	case exitCode != 0:
		return &ExitCodeError{Code: exitCode}
	default:
		return nil
	}
}

// SkopeoWrapperError marks err as a failure of a wrapper of skopeo or oras
// itself, or as a failure of store hold.
func SkopeoWrapperError(err error) error {
	return &ExitCodeError{Code: SkopeoWrapperFailure, Err: err}
}

// Exit writes err to w as "error: <err>" and returns the exit code for it:
// the Code of an ExitCodeError, else 1. It writes nothing for an
// ExitCodeError without Err.
func Exit(w io.Writer, err error) int {
	if e, ok := errors.AsType[*ExitCodeError](err); ok {
		if e.Err != nil {
			_, _ = fmt.Fprintln(w, "error:", e.Err)
		}

		return e.Code
	}

	_, _ = fmt.Fprintln(w, "error:", err)

	return 1
}
