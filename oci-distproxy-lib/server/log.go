package server

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"

	"github.com/sirupsen/logrus"
)

const (
	// instanceIdKey is a context key that the registry reads whenever it
	// creates a log entry. The registry copies the value into the entry's
	// fields under the same name. The key of the registry's context logger
	// is unexported, so this key is the only context value that reaches
	// every entry.
	instanceIdKey = "instance.id"

	// goVersionField is a field the registry adds to every entry. It
	// describes the process, so the hook does not forward it.
	goVersionField = "go.version"

	responseStatusField      = "http.response.status"
	responseWithErrorMessage = "response completed with error"
)

// forwardRegistryLogs routes the entries of the logrus standard logger to the
// slog logger of the server that created them. logrus itself writes nothing.
//
// The level is the lowest one, so every entry reaches the hook and the slog
// handler decides what to keep. The formatter skips the formatting work for
// the discarded output.
func forwardRegistryLogs() {
	logrus.SetLevel(logrus.TraceLevel)
	logrus.SetOutput(io.Discard)
	logrus.SetFormatter(discardFormatter{})
	logrus.AddHook(forwardHook{})
}

// withLogDestination returns a context under which the registry's log
// entries carry dest.
func withLogDestination(ctx context.Context, dest *logDestination) context.Context {
	return logContext{Context: ctx, dest: dest}
}

// logHandler attaches dest to each request. The registry builds its request
// logger from the request context. The context of the app does not reach it.
type logHandler struct {
	next http.Handler
	dest *logDestination
}

func (h logHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.next.ServeHTTP(w, r.WithContext(withLogDestination(r.Context(), h.dest)))
}

// logDestination is the value under instanceIdKey. It carries the logger of
// one server. The process-wide hook finds the logger in the entry itself, so
// no table of servers is needed.
type logDestination struct {
	logger *slog.Logger
}

func newLogDestination(logger *slog.Logger) *logDestination {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &logDestination{logger: logger}
}

type forwardHook struct{}

func (forwardHook) Levels() []logrus.Level {
	return logrus.AllLevels
}

// Fire always returns nil. logrus prints a hook error to the process's
// stderr, and a failure to log has no better place to go.
func (forwardHook) Fire(e *logrus.Entry) error {
	dest, ok := e.Data[instanceIdKey].(*logDestination)
	if !ok {
		return nil
	}

	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}

	level := entryLevel(e)

	handler := dest.logger.Handler()
	if !handler.Enabled(ctx, level) {
		return nil
	}

	record := slog.NewRecord(e.Time, level, e.Message, 0)

	// Sorted keys give entries with the same fields the same attribute order.
	for _, key := range slices.Sorted(maps.Keys(e.Data)) {
		if key == instanceIdKey || key == goVersionField {
			continue
		}

		record.AddAttrs(slog.Any(key, e.Data[key]))
	}

	_ = handler.Handle(ctx, record)

	return nil
}

// entryLevel maps the level of e to slog.
//
// The registry logs every error response at error level, including the 404
// of a missing manifest or blob that clients probe for in every push. A
// response below 500 reports an error of the client, so its entry drops to
// debug.
func entryLevel(e *logrus.Entry) slog.Level {
	if e.Level == logrus.ErrorLevel && e.Message == responseWithErrorMessage {
		status, ok := e.Data[responseStatusField].(int)
		if ok && status < http.StatusInternalServerError {
			return slog.LevelDebug
		}
	}

	switch e.Level {
	case logrus.PanicLevel:
		return slog.LevelError + 8
	case logrus.FatalLevel:
		return slog.LevelError + 4
	case logrus.ErrorLevel:
		return slog.LevelError
	case logrus.WarnLevel:
		return slog.LevelWarn
	case logrus.InfoLevel:
		return slog.LevelInfo
	case logrus.DebugLevel:
		return slog.LevelDebug
	default:
		return slog.LevelDebug - 4
	}
}

// logContext answers instanceIdKey with dest, the way the registry's own
// background context answers it with an instance id. The registry looks the
// key up as a plain string, and context.WithValue is documented against keys
// of built-in types.
type logContext struct {
	context.Context
	dest *logDestination
}

func (c logContext) Value(key any) any {
	if key == instanceIdKey {
		return c.dest
	}

	return c.Context.Value(key)
}

type discardFormatter struct{}

func (discardFormatter) Format(*logrus.Entry) ([]byte, error) {
	return nil, nil
}
