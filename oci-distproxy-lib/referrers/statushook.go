package referrers

import "net/http"

// statusHook runs onFinal before the final status line goes out, so onFinal
// can still add response headers.
type statusHook struct {
	http.ResponseWriter
	onFinal     func(code int)
	wroteHeader bool
}

func (w *statusHook) WriteHeader(code int) {
	if !w.wroteHeader && code >= http.StatusOK {
		w.wroteHeader = true
		w.onFinal(code)
	}

	w.ResponseWriter.WriteHeader(code)
}

func (w *statusHook) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}

	return w.ResponseWriter.Write(b)
}

func (w *statusHook) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
