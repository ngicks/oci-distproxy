package cli

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/cmdsignals"
)

// Main runs execute with a context that an exit signal of cmdsignals ends,
// writes its error to stderr as Exit does and returns the exit code of the
// process.
//
// An error that is the error of the ended context becomes the signal error,
// so it exits with 1 and names the signal. An error that wraps the cause of
// the context keeps its own exit code, such as the 125 of a wrapper.
func Main(execute func(ctx context.Context) error, stderr io.Writer) int {
	n, ctx, cancel := cmdsignals.NotifyContext(context.Background())

	var wg sync.WaitGroup
	wg.Go(n.Run)

	err := execute(ctx)

	// Check before cancel(nil) below — that call would set ctx.Err() and
	// manufacture a false positive.
	if err != nil && errors.Is(err, ctx.Err()) {
		if sigErr, ok := errors.AsType[*cmdsignals.SignalReceivedError](context.Cause(ctx)); ok {
			err = sigErr
		}
	}

	cancel(nil)
	n.Stop()
	wg.Wait()

	if err != nil {
		return Exit(stderr, err)
	}

	return 0
}
