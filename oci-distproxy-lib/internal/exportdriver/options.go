package exportdriver

import (
	"log/slog"
)

// Option configures the driver of an export layout.
type Option func(*Options)

// Options holds what the options of an export layout set.
type Options struct {
	// Logger receives the warnings of the driver. It is never nil after
	// NewOptions.
	Logger *slog.Logger
}

// WithLogger sets the logger of the warnings of the driver. Nil discards
// them.
func WithLogger(l *slog.Logger) Option {
	return func(o *Options) {
		o.Logger = l
	}
}

// NewOptions applies opts over the defaults.
func NewOptions(opts ...Option) Options {
	var o Options

	for _, opt := range opts {
		opt(&o)
	}

	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}

	return o
}
