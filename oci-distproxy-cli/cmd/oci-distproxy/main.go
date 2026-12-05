// Command oci-distproxy serves a store as an OCI registry.
package main

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/cmd/oci-distproxy/commands"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/internal/cmdsignals"
)

func main() {
	n, ctx, cancel := cmdsignals.NotifyContext(context.Background())

	var wg sync.WaitGroup
	wg.Go(n.Run)

	err := commands.Execute(ctx)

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
		os.Exit(cli.Exit(os.Stderr, err))
	}
}
