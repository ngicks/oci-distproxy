package exportlayout_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"sync"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"
)

// TestAliasCopyFailureLeavesNoFile fails the copy of the second pool file
// at each step and checks that no file of its name, complete or not, stays.
func TestAliasCopyFailureLeavesNoFile(t *testing.T) {
	for _, c := range aliasCases {
		for _, step := range []string{"write", "move"} {
			t.Run(string(c.layout)+"/"+step, func(t *testing.T) {
				forEachStore(t, func(t *testing.T, st store) {
					inner := &failingCopy{StorageDriver: st.open(t)}
					d := newExport(t, inner, c.layout, io.Discard)
					content := bytes.Repeat([]byte("large layer "), 100_000)
					canonical, alias := digest.FromBytes(content), digest.SHA512.FromBytes(content)

					putPool(t, d, content)
					inner.fail(step)

					err := d.PutContent(t.Context(), layerLink(alias), []byte(canonical))
					if !errors.Is(err, errInjected) {
						t.Errorf("PutContent: %v, want the injected error", err)
					}

					aliasFile := c.poolFile(alias)
					for _, e := range storeEntries(t, st, path.Dir(aliasFile)) {
						if strings.HasPrefix(e, path.Base(aliasFile)) {
							t.Errorf("file left: %s", e)
						}
					}

					assertLinkMissing(t, d, layerLink(alias))
				})
			})
		}
	}
}

var errInjected = errors.New("injected")

// failingCopy fails the writes or the move of the next copy once fail is
// called.
type failingCopy struct {
	storagedriver.StorageDriver

	mu   sync.Mutex
	step string
}

func (d *failingCopy) fail(step string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.step = step
}

func (d *failingCopy) failing(step string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.step == step
}

func (d *failingCopy) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	w, err := d.StorageDriver.Writer(ctx, p, appendMode)
	if err != nil || !d.failing("write") {
		return w, err
	}

	return &failingWriter{FileWriter: w}, nil
}

func (d *failingCopy) Move(ctx context.Context, source, dest string) error {
	if d.failing("move") {
		return errInjected
	}

	return d.StorageDriver.Move(ctx, source, dest)
}

// failingWriter takes the first write and fails the next, so a part of the
// blob reaches the temporary file.
type failingWriter struct {
	storagedriver.FileWriter

	writes int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > 1 {
		return 0, errInjected
	}

	return w.FileWriter.Write(p)
}
