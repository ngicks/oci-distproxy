package distproxy

import (
	"context"
	"fmt"
	"io"
)

// Serve builds the lib server from cfg and serves until ctx ends.
//
// It opens the store cfg.Store locates and refuses a store that holds
// another layout than cfg.Store.Layout. It creates a missing store directory
// and the stage directory of a written url store unless the server is
// read-only. It removes a stage directory it created before it returns. It
// writes the warnings about the store and then "listening on <addr>" to
// stderr once the server listens. The registry's warnings and errors, and the
// warning of the export driver about a blob it stores twice, go to stderr as
// slog text lines. The end of ctx is a clean stop and returns nil. An
// interrupt of the terminal also ends the ssh commands of an --ssh store,
// and their end after the end of ctx is part of that clean stop.
//
// Serve holds the lock of a store directory while it serves: a shared lock
// when read-only and an exclusive lock otherwise. It waits for a lock that
// another process holds and writes one note to stderr. The end of ctx
// during that wait returns an error that wraps the cause of ctx.
func Serve(ctx context.Context, cfg Config, stderr io.Writer) error {
	s, err := startSession(
		ctx, cfg, cfg.Serve.ReadOnly, true, false, cfg.Serve.Addr, "", stderr, false,
	)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	// Package cli imports this package, so the line is written here to avoid
	// an import cycle. A failed write leaves the server serving.
	_, _ = fmt.Fprintf(stderr, "listening on %s\n", s.Addr())

	s.wait()

	if err := s.closeAfter(ctx); err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	return nil
}

// writeWarnings writes the lines of cli.Warnings. Package cli imports this
// package, so Serve cannot call cli.Warnings.
func writeWarnings(w io.Writer, warnings []error) {
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(w, "warning: %v\n", warning)
	}
}
