package distproxy

import (
	"fmt"
	"io"

	ocidigest "github.com/opencontainers/go-digest"
)

// gpgResult is the result of one ref of gpg sign or gpg verify.
type gpgResult struct {
	// done counts the manifests signed or verified.
	done int
	// already counts the manifests gpg sign found signed.
	already int
	// failures are empty for a ref that passed.
	failures []gpgFailure
}

// gpgFailure is a reason a ref failed. digest names the manifest, and is
// empty for a failure of the ref as a whole.
type gpgFailure struct {
	digest ocidigest.Digest
	reason string
}

func (f gpgFailure) String() string {
	if f.digest == "" {
		return f.reason
	}

	return f.digest.String() + ": " + f.reason
}

// gpgReport writes the line of each ref as it finishes and a summary.
type gpgReport struct {
	w       io.Writer
	command string
	total   int
	started int
	failed  int
}

func (r *gpgReport) add(ref string, res gpgResult) {
	r.started++

	if len(res.failures) > 0 {
		r.failed++
	}

	switch {
	case len(res.failures) == 0 && r.command == gpgSignCommand:
		_, _ = fmt.Fprintf(r.w, "signed %s: %d manifests signed, %d already signed\n",
			ref, res.done, res.already)
	case len(res.failures) == 0:
		_, _ = fmt.Fprintf(r.w, "verified %s: %d manifests\n", ref, res.done)
	case r.command == gpgSignCommand:
		for _, f := range res.failures {
			_, _ = fmt.Fprintf(r.w, "failed %s: %s\n", ref, f)
		}
	default:
		_, _ = fmt.Fprintf(r.w, "failed %s:\n", ref)

		for _, f := range res.failures {
			_, _ = fmt.Fprintf(r.w, "  %s\n", f)
		}
	}
}

func (r *gpgReport) summary() {
	verb := "verified"
	if r.command == gpgSignCommand {
		verb = "signed"
	}

	summary := fmt.Sprintf("%s: %d of %d refs %s, %d failed",
		r.command, r.started-r.failed, r.total, verb, r.failed)
	if r.started < r.total {
		summary += fmt.Sprintf(", %d not started", r.total-r.started)
	}

	_, _ = fmt.Fprintln(r.w, summary)
}
