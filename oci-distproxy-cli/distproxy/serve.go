package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

// Serve builds the lib server from cfg and serves until ctx ends.
//
// It creates cfg.Serve.Dir when missing and writes "listening on <addr>" to
// stderr once the server listens. The registry's warnings and errors go to
// stderr as slog text lines. The end of ctx is a clean stop and returns nil.
func Serve(ctx context.Context, cfg Config, stderr io.Writer) error {
	if err := cfg.Serve.validateForServe(); err != nil {
		return err
	}

	dir := cfg.Serve.Dir

	// A read-only server must not change the disk, so it creates nothing.
	if !cfg.Serve.ReadOnly {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("serve: create store directory %q: %w", dir, err)
		}
	}

	osFsys, err := osfs.NewFs(dir)
	if err != nil {
		return fmt.Errorf("serve: open store directory %q: %w", dir, err)
	}

	fsys := vroot.Widen(osFsys)
	if cfg.Serve.ReadOnly {
		// The registry rejects writes over HTTP by itself. The wrapper also
		// stops any write the registry would make on its own.
		fsys = vroot.Widen(vroot.NewReadOnlyFs(fsys))
	}

	driver := vrootdriver.New(fsys)
	// The referrers index and the tags live in the store, so the layout
	// reads and writes through the driver the registry uses.
	layout := registrylayout.New(driver)

	running, err := server.Start(
		ctx,
		server.Config{
			Driver:    driver,
			Index:     layout,
			Manifests: layout,
			ReadOnly:  cfg.Serve.ReadOnly,
			WriteOnce: cfg.Serve.WriteOnce,
			Tags:      layout,
			// Errors of clients arrive at debug level, so warn level shows
			// faults of the server without a line per missing image.
			Logger: slog.New(
				slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}),
			),
		},
		cfg.Serve.Addr,
	)
	if err != nil {
		return fmt.Errorf("serve: store directory %q: %w", dir, err)
	}

	// Package cli imports this package, so the line is written here to avoid
	// an import cycle. A failed write leaves the server serving.
	_, _ = fmt.Fprintf(stderr, "listening on %s\n", running.Addr())

	if err := running.Wait(); err != nil {
		return fmt.Errorf("serve: store directory %q: %w", dir, err)
	}

	return nil
}

var errNoStoreDir = errors.New(
	"serve: no store directory: set --dir, serve.dir in the config file, or " +
		EnvPrefix + "SERVE_DIR",
)

// validateForServe reports what serve needs beyond Config.Validate. The
// config subcommand shows a config without a store directory, so this check
// belongs to serve alone.
func (c ServeConfig) validateForServe() error {
	if c.Dir == "" {
		return errNoStoreDir
	}

	return nil
}
