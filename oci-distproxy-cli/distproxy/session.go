package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

// Session is a store served on a local address, or through its handler only.
type Session struct {
	store   openedStore
	addr    net.Addr
	handler http.Handler
	group   *errgroup.Group
	close   func(interrupted bool) error
}

// SessionOption configures StartSession.
type SessionOption struct {
	// ReadOnly rejects every write. The server is also read-only when
	// cfg.Serve.ReadOnly is set or the store takes no writes.
	ReadOnly bool
	// NoListen serves the store through Handler only. No listener opens, so
	// no process and no other user of the host reaches the store. A wrapper
	// that reads the store in process and hands no address to a child sets
	// it.
	NoListen bool
	// Signatures serves the signatures extension of server.Config.Signatures,
	// which podman and skopeo read for a signedBy policy. Such a client also
	// sends every signature of an image it copies to the store to the
	// extension, and the server takes no writes there. A session for such a
	// copy therefore leaves it unset.
	Signatures bool
	// Stderr receives the warnings about the store, the note about a wait for
	// the lock of a store directory, and the registry's warnings and errors.
	// Nil discards them.
	Stderr io.Writer
	// flags names the store flags in error messages. A side of a copy sets
	// it, because the flags of the source and the destination carry a
	// prefix.
	flags storeFlags
	// detached keeps the session serving after ctx ended, until Close. ctx
	// then bounds the open of the store only, which includes the wait for
	// the lock of a store directory. A wrapper whose child may still use the
	// store while it handles an interrupt sets it.
	detached bool
}

// StartSession opens the store of cfg and serves it on a random port of
// 127.0.0.1 until Close is called. With opt.NoListen it serves the store
// through Handler only.
//
// The end of ctx ends the open of the store and a wait for the lock of a
// store directory. After the open, the end of ctx stops the server as well.
// A session that a wrapper of this package starts for a child process keeps
// serving instead, until Close.
//
// A session is private to one run of a wrapper. A listening session hands
// its address to a child process, and a session of SessionOption.NoListen
// serves the wrapper in process. StartSession ignores cfg.Serve.Addr: a fixed
// address could collide with a running serve or with a second wrapper run,
// and any address but loopback would expose the store to the network. The
// write-once setting comes from cfg.Serve.WriteOnce.
//
// The caller calls Close to release the store, also after ctx ended.
func StartSession(ctx context.Context, cfg Config, opt SessionOption) (*Session, error) {
	stderr := opt.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	s, err := startSession(
		ctx, cfg, opt.ReadOnly || cfg.Serve.ReadOnly, !opt.NoListen, opt.Signatures, "127.0.0.1:0",
		opt.flags, stderr, opt.detached,
	)
	if err != nil {
		return nil, fmt.Errorf("start session: %w", err)
	}

	return s, nil
}

// Addr returns the host and port the server listens on. It returns "" for a
// session of SessionOption.NoListen.
func (s *Session) Addr() string {
	if s.addr == nil {
		return ""
	}

	return s.addr.String()
}

// Handler serves the registry API without a network round trip.
//
// It is the handler the listener serves, if any, so requests through either
// share the state the registry keeps in memory.
func (s *Session) Handler() http.Handler {
	return s.handler
}

// Close stops the server and closes the store. It waits up to
// sessionShutdownTimeout for requests in flight. It returns the first error of
// serving, of the shutdown and of closing the store, and the same error on
// every later call.
func (s *Session) Close() error {
	return s.close(false)
}

// closeAfter is Close at the end of a run whose context is ctx. An ended ctx
// marks an interrupt, and the store then takes the end of its own programs
// by the same interrupt as a clean end. See openSshStore.
func (s *Session) closeAfter(ctx context.Context) error {
	return s.close(ctx.Err() != nil)
}

// The values of server.Start, which keeps them unexported.
const (
	sessionShutdownTimeout   = 10 * time.Second
	sessionReadHeaderTimeout = 30 * time.Second
)

// startSession is StartSession and the start of Serve. It listens on addr
// when listen is set, and serves through the handler only otherwise. It
// serves the signatures extension when signatures is set.
// It writes the warnings about the store to stderr. Its errors name the
// store and carry no prefix of the caller. They name the store flags with
// the prefix flags. With detached it serves after ctx ended, until Close.
// ctx then bounds the open of the store only.
//
// server.Start does not expose its handler, and a second server.New on the
// same driver would keep a second copy of the registry's in-memory state.
// startSession therefore builds the handler once and serves it the way
// server.Start does.
func startSession(
	ctx context.Context,
	cfg Config,
	readOnly, listen, signatures bool,
	addr string,
	flags storeFlags,
	stderr io.Writer,
	detached bool,
) (_ *Session, err error) {
	store, err := openStore(
		ctx,
		cfg.Store,
		sshRemote{bin: cfg.Ssh.Bin, farBin: cfg.Scp.RemoteBin},
		readOnly,
		flags,
		stderr,
	)
	if err != nil {
		return nil, err
	}

	openCtx := ctx

	defer func() {
		if err != nil {
			if cerr := store.close(openCtx.Err() != nil); cerr != nil {
				err = errors.Join(err, fmt.Errorf("close %s: %w", store.location, cerr))
			}
		}
	}()

	if detached {
		ctx = context.WithoutCancel(ctx)
	}

	// Errors of clients arrive at debug level, so warn level shows faults of
	// the server without a line per missing image. The export driver warns
	// through the same logger when it stores a blob twice.
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	driver, warnings, err := store.exportDriver(ctx, exportlayout.WithLogger(logger))
	if err != nil {
		return nil, err
	}

	writeWarnings(stderr, warnings)

	// The referrers index and the tags live in the store, so the layout
	// reads and writes through the driver the registry uses.
	layout := registrylayout.New(driver)

	// Close ends the registry's background work and the server without
	// waiting for the caller's ctx.
	serveCtx, cancel := context.WithCancel(ctx)

	handler, err := server.New(serveCtx, server.Config{
		Driver:         driver,
		Index:          layout,
		Manifests:      layout,
		ReadOnly:       readOnly || store.readOnly,
		WriteOnce:      cfg.Serve.WriteOnce,
		Tags:           layout,
		Signatures:     signatures,
		SignatureStore: layout,
		Logger:         logger,
	})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("%s: %w", store.location, err)
	}

	s := &Session{
		store:   store,
		handler: handler,
		// Without a listener nothing serves in the background, and Wait of
		// the empty group returns at once.
		group: &errgroup.Group{},
	}

	if listen {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("%s: listen %q: %w", store.location, addr, err)
		}

		s.addr = ln.Addr()
		s.group = serveHandler(serveCtx, ln, handler)
	}

	var (
		closeOnce sync.Once
		closeErr  error
	)

	s.close = func(interrupted bool) error {
		closeOnce.Do(func() {
			cancel()

			// The store closes after the server stopped, so no request reads
			// a closed store.
			serveErr := s.group.Wait()
			storeErr := closeStore(store, interrupted)

			if serveErr != nil {
				closeErr = fmt.Errorf("%s: %w", store.location, serveErr)
				return
			}

			closeErr = storeErr
		})

		return closeErr
	}

	return s, nil
}

// wait blocks until the server stops because ctx ended or serving failed.
// It returns at once for a session without a listener.
func (s *Session) wait() {
	_ = s.group.Wait()
}

// serveHandler serves handler on ln until ctx ends or serving fails, and
// then shuts the server down within sessionShutdownTimeout.
func serveHandler(ctx context.Context, ln net.Listener, handler http.Handler) *errgroup.Group {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: sessionReadHeaderTimeout,
	}

	group, groupCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}

		return fmt.Errorf("serve: %w", err)
	})

	group.Go(func() error {
		<-groupCtx.Done()

		// The shutdown deadline derives from an uncancelled copy of ctx to
		// give requests in flight time to finish.
		shutdownCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx), sessionShutdownTimeout,
		)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			return fmt.Errorf("shutdown: %w", err)
		}

		return nil
	})

	return group
}

func closeStore(store openedStore, interrupted bool) error {
	if err := store.close(interrupted); err != nil {
		return fmt.Errorf("close %s: %w", store.location, err)
	}

	return nil
}
