package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry/handlers"
	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/factory"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/referrers"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/writeonce"
)

// Config configures the registry server.
type Config struct {
	// Driver is the storage driver the registry stores through.
	Driver storagedriver.StorageDriver
	// ReadOnly makes the registry reject every write request.
	ReadOnly bool
	// Index is the referrers index. Nil disables the referrers API.
	Index referrers.Index
	// Manifests reads manifests for the referrers API. Required when Index is set.
	Manifests referrers.ManifestReader
	// Signatures serves the read side of the registry signatures extension.
	// podman and skopeo read the extension. GET /v2/ answers with the header
	// X-Registry-Supports-Signatures. GET
	// /extensions/v2/<name>/signatures/<digest> lists the signatures of the
	// manifest. The signatures come from the signature artifacts among the
	// referrers of the manifest. See simplesigning.NewHandler. Index and
	// SignatureStore are required when it is set.
	//
	// A client that reads the header never falls back to a lookaside store.
	// Such a client fails every pull whose signature request fails. A server
	// for clients that need no signatures leaves it unset.
	Signatures bool
	// SignatureStore reads the referrer manifests and the signature blobs for
	// the signatures extension. Required when Signatures is set.
	SignatureStore SignatureStore
	// WriteOnce rejects tag changes and suppresses rewrites. Tags is required when it is set.
	//
	// The registry stores through Driver wrapped by writeonce.NewDriver.
	// Index, Manifests and Tags may stay on the unwrapped Driver: the
	// referrers index skips an existing entry, and the content of an entry is
	// determined by its path, so it never rewrites or changes content.
	WriteOnce bool
	Tags      writeonce.TagResolver
	// Logger receives the log entries of the registry. Nil discards them.
	//
	// Entries keep their level, except that the error entry the registry
	// writes for every error response below 500 arrives at debug level. Such
	// responses include the 404 that clients probe for in every push. They
	// report an error of the client and no fault of the server. An error entry
	// of a 5xx response carries the error code, message and detail as the
	// attributes err.code, err.message and err.detail.
	//
	// A few entries of the registry carry no reference to the server that
	// caused them and are dropped: the registry's notice about a path deleted
	// during a directory walk and its report of a malformed upload state path.
	Logger *slog.Logger
}

// SignatureStore reads what the signatures extension serves.
// registrylayout.Store implements it.
type SignatureStore interface {
	simplesigning.ManifestReader
	simplesigning.BlobReader
}

// New returns a handler that serves the OCI distribution API from cfg.Driver.
//
// The registry stops its background work when ctx ends.
func New(ctx context.Context, cfg Config) (http.Handler, error) {
	if cfg.Driver == nil {
		return nil, errors.New("server.New: Config.Driver is nil")
	}

	if cfg.Index != nil && cfg.Manifests == nil {
		return nil, errors.New("server.New: Config.Index is set without Config.Manifests")
	}

	if cfg.Signatures && (cfg.Index == nil || cfg.SignatureStore == nil) {
		return nil, errors.New(
			"server.New: Config.Signatures is set without Config.Index or Config.SignatureStore",
		)
	}

	if cfg.WriteOnce && cfg.Tags == nil {
		return nil, errors.New("server.New: Config.WriteOnce is set without Config.Tags")
	}

	setup()

	if cfg.WriteOnce {
		cfg.Driver = writeonce.NewDriver(cfg.Driver)
	}

	dest := newLogDestination(cfg.Logger)

	var handler http.Handler = handlers.NewApp(withLogDestination(ctx, dest), registryConfig(cfg))

	if cfg.Index != nil {
		handler = referrers.NewHandler(handler, cfg.Index, cfg.Manifests)
	}

	if cfg.Signatures {
		handler = simplesigning.NewHandler(
			handler, cfg.Index, cfg.SignatureStore, cfg.SignatureStore, cfg.Logger,
		)
	}

	// The write-once check runs first so that a rejected tag change never
	// reaches the referrers index.
	if cfg.WriteOnce {
		handler = writeonce.NewHandler(handler, cfg.Tags)
	}

	// The wrapper is outermost because the referrers index and the tag
	// check also read through drivers that log with the request context.
	return logHandler{next: handler, dest: dest}, nil
}

// Running is a server that listens.
type Running struct {
	addr  net.Addr
	group *errgroup.Group
}

// Start listens on addr and serves in the background until ctx ends.
// The address "127.0.0.1:0" picks a random port.
func Start(ctx context.Context, cfg Config, addr string) (*Running, error) {
	handler, err := New(ctx, cfg)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("server.Start: listen %q: %w", addr, err)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}

	group, groupCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}

		return fmt.Errorf("server: serve: %w", err)
	})

	group.Go(func() error {
		<-groupCtx.Done()

		// groupCtx ends when ctx ends or Serve fails. The shutdown deadline
		// derives from an uncancelled copy of ctx to give in-flight requests
		// time to finish.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			return fmt.Errorf("server: shutdown: %w", err)
		}

		return nil
	})

	return &Running{addr: ln.Addr(), group: group}, nil
}

// Addr returns the address the server listens on.
func (r *Running) Addr() net.Addr {
	return r.addr
}

// Wait blocks until the server stops and returns the error of serving or of
// the shutdown.
func (r *Running) Wait() error {
	return r.group.Wait()
}

const (
	// driverName is the name the factory knows the injected driver by.
	// handlers.NewApp only creates drivers through the factory, so the
	// driver value travels to it inside the storage parameters.
	driverName      = "oci-distproxy-injected"
	driverParamName = "driver"

	shutdownTimeout   = 10 * time.Second
	readHeaderTimeout = 30 * time.Second

	// catalogMaxEntries mirrors the default the configuration parser applies.
	// A hand-built configuration skips the parser, and zero makes every
	// catalog request return an empty page.
	catalogMaxEntries = 1000
)

// setup is package-level because the driver factory and the logrus standard
// logger are process-wide. factory.Register panics on a second registration
// under the same name.
//
// The registry logs through the logrus standard logger. The context key of
// its per-request logger sits in an internal package that this module cannot
// import. Each server instead puts its logger into the contexts the registry
// logs with, and one hook on the standard logger forwards every entry to the
// logger it carries. The level, output, formatter and hook of the standard
// logger stay process-wide. Every other user of the standard logger in the
// process loses its output, and an entry without a server's logger is dropped.
var setup = sync.OnceFunc(func() {
	factory.Register(driverName, injectedDriverFactory{})
	forwardRegistryLogs()
})

type injectedDriverFactory struct{}

func (injectedDriverFactory) Create(
	_ context.Context,
	parameters map[string]any,
) (storagedriver.StorageDriver, error) {
	d, ok := parameters[driverParamName].(storagedriver.StorageDriver)
	if !ok || d == nil {
		return nil, fmt.Errorf(
			"server: storage parameter %q holds %T, want a storage driver",
			driverParamName,
			parameters[driverParamName],
		)
	}

	return d, nil
}

func registryConfig(cfg Config) *configuration.Configuration {
	config := &configuration.Configuration{}

	config.HTTP.Secret = rand.Text()
	config.Catalog.MaxEntries = catalogMaxEntries
	config.Storage = configuration.Storage{
		// NewApp writes into the driver parameters, so every call builds a
		// fresh map.
		driverName: configuration.Parameters{driverParamName: cfg.Driver},
		"delete":   configuration.Parameters{"enabled": true},
		// Clients reach the blobs only through this server.
		"redirect": configuration.Parameters{"disable": true},
		"maintenance": configuration.Parameters{
			// NewApp type-asserts these two sections to map[any]any and
			// panics on any other type.
			// The purger walks the whole store in a background goroutine
			// that outlives the handler, and in-process servers are too
			// short-lived to accumulate stale uploads.
			"uploadpurging": map[any]any{"enabled": false},
			"readonly":      map[any]any{"enabled": cfg.ReadOnly},
		},
	}

	return config
}
