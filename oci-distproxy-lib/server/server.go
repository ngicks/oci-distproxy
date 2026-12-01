package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry/handlers"
	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/factory"
	"github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/referrers"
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
	// WriteOnce rejects tag changes and suppresses rewrites. Tags is required when it is set.
	//
	// The registry stores through Driver wrapped by writeonce.NewDriver.
	// Index, Manifests and Tags may stay on the unwrapped Driver: the
	// referrers index skips an existing entry, and the content of an entry is
	// determined by its path, so it never rewrites or changes content.
	WriteOnce bool
	Tags      writeonce.TagResolver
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

	if cfg.WriteOnce && cfg.Tags == nil {
		return nil, errors.New("server.New: Config.WriteOnce is set without Config.Tags")
	}

	setup()

	if cfg.WriteOnce {
		cfg.Driver = writeonce.NewDriver(cfg.Driver)
	}

	var handler http.Handler = handlers.NewApp(ctx, registryConfig(cfg))

	if cfg.Index != nil {
		handler = referrers.NewHandler(handler, cfg.Index, cfg.Manifests)
	}

	// The write-once check runs first so that a rejected tag change never
	// reaches the referrers index.
	if cfg.WriteOnce {
		handler = writeonce.NewHandler(handler, cfg.Tags)
	}

	return handler, nil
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

// setup is package-level because factory.Register is process-wide and
// panics on a second registration under the same name.
var setup = sync.OnceFunc(func() {
	factory.Register(driverName, injectedDriverFactory{})
	silenceRegistryLogs()
})

// silenceRegistryLogs keeps the embedded registry from writing to stderr.
//
// The registry logs through the logrus standard logger. Its per-instance
// logger hook sits in an internal package that this module cannot import, so
// the only public lever is the process-wide standard logger. Error level is
// not quiet enough because the registry logs ordinary 4xx responses as
// errors. A caller that wants the registry logs raises the level again with
// logrus.SetLevel after the first New.
//
// This is a dirty workaround. It changes the level of every user of the
// logrus standard logger in the process and overrides a level a caller set
// before the first New. It also drops the registry's own reports of
// failures, including the storage errors behind a 500 response. The scoped
// alternative recognises the registry's internal logger context key by
// reflection, which depends on unexported names of the registry.
func silenceRegistryLogs() {
	logrus.SetLevel(logrus.PanicLevel)
}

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
