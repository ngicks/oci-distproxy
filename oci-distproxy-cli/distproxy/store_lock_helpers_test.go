package distproxy

import (
	"os"
	"strings"
	"sync"
	"testing"
)

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 0 {
		t.Errorf("%s holds %v, want nothing", dir, entries)
	}
}

// noteWriter collects what is written to it and closes written at the first
// write.
type noteWriter struct {
	mu      sync.Mutex
	b       strings.Builder
	once    sync.Once
	written chan struct{}
}

func newNoteWriter() *noteWriter {
	return &noteWriter{written: make(chan struct{})}
}

func (w *noteWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	n, err := w.b.Write(p)
	w.once.Do(func() { close(w.written) })

	return n, err
}

func (w *noteWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.String()
}
