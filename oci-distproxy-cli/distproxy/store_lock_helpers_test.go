package distproxy

import (
	"os"
	"slices"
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

// lineWriter collects what is written to it and lets a test wait for a
// text in it.
type lineWriter struct {
	mu sync.Mutex
	b  strings.Builder
	// changed is closed and replaced at each write.
	changed chan struct{}
}

func newLineWriter() *lineWriter {
	return &lineWriter{changed: make(chan struct{})}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	n, err := w.b.Write(p)
	close(w.changed)
	w.changed = make(chan struct{})

	return n, err
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.String()
}

// waitLine waits until a line that holds text was written.
func (w *lineWriter) waitLine(t *testing.T, text string) {
	t.Helper()

	timeout := testDeadline(t).Done()

	for {
		w.mu.Lock()
		found := slices.ContainsFunc(strings.Split(w.b.String(), "\n"), func(l string) bool {
			return strings.Contains(l, text)
		})
		changed := w.changed
		w.mu.Unlock()

		if found {
			return
		}

		select {
		case <-changed:
		case <-timeout:
			t.Fatalf("no line with %q; written:\n%s", text, w.String())
		}
	}
}
