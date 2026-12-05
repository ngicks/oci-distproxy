package distproxy

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

// Serve builds the lib server from cfg and serves until ctx ends.
//
// It opens the store cfg.Store locates and refuses a store that holds
// another layout than cfg.Store.Layout. It creates a missing store directory
// and the stage directory of a written url store unless the server is
// read-only. It removes a stage directory it created before it returns. It writes the warnings
// about the store and
// then "listening on <addr>" to stderr once the server listens. The
// registry's warnings and errors, and the warning of the export driver about
// a blob it stores twice, go to stderr as slog text lines. The end of ctx is
// a clean stop and returns nil.
func Serve(ctx context.Context, cfg Config, stderr io.Writer) (err error) {
	s, err := openStore(ctx, cfg.Store, cfg.Serve.ReadOnly)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	defer func() {
		if cerr := s.close(); cerr != nil && err == nil {
			err = fmt.Errorf("serve: close %s: %w", s.location, cerr)
		}
	}()

	// Errors of clients arrive at debug level, so warn level shows faults of
	// the server without a line per missing image. The export driver warns
	// through the same logger when it stores a blob twice.
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	driver, warnings, err := s.exportDriver(ctx, exportlayout.WithLogger(logger))
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	writeWarnings(stderr, warnings)

	// The referrers index and the tags live in the store, so the layout
	// reads and writes through the driver the registry uses.
	layout := registrylayout.New(driver)

	running, err := server.Start(
		ctx,
		server.Config{
			Driver:    driver,
			Index:     layout,
			Manifests: layout,
			ReadOnly:  cfg.Serve.ReadOnly || s.readOnly,
			WriteOnce: cfg.Serve.WriteOnce,
			Tags:      layout,
			Logger:    logger,
		},
		cfg.Serve.Addr,
	)
	if err != nil {
		return fmt.Errorf("serve: %s: %w", s.location, err)
	}

	// Package cli imports this package, so the line is written here to avoid
	// an import cycle. A failed write leaves the server serving.
	_, _ = fmt.Fprintf(stderr, "listening on %s\n", running.Addr())

	if err := running.Wait(); err != nil {
		return fmt.Errorf("serve: %s: %w", s.location, err)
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
