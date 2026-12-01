package vrootdriver

import (
	"bufio"
	"context"
	"errors"
	"fmt"

	"github.com/ngicks/go-fsys-helper/vroot"
)

// fileWriter writes straight into the target file, so Commit only needs to
// flush and sync, and Cancel removes the file.
type fileWriter struct {
	fsys      vroot.Fs[vroot.File]
	subPath   string
	file      vroot.File
	bw        *bufio.Writer
	size      int64
	closed    bool
	committed bool
	cancelled bool
}

func (w *fileWriter) Write(p []byte) (int, error) {
	switch {
	case w.closed:
		return 0, fmt.Errorf("vrootdriver: write %q: already closed", w.subPath)
	case w.committed:
		return 0, fmt.Errorf("vrootdriver: write %q: already committed", w.subPath)
	case w.cancelled:
		return 0, fmt.Errorf("vrootdriver: write %q: already cancelled", w.subPath)
	}

	n, err := w.bw.Write(p)
	w.size += int64(n)

	if err != nil {
		return n, mapErr("write", w.subPath, err)
	}

	return n, nil
}

func (w *fileWriter) Size() int64 {
	return w.size
}

func (w *fileWriter) Close() error {
	if w.closed {
		return fmt.Errorf("vrootdriver: close %q: already closed", w.subPath)
	}

	w.closed = true

	var err error
	if !w.committed {
		err = w.flush()
	}

	if cErr := w.file.Close(); cErr != nil {
		err = errors.Join(err, mapErr("close", w.subPath, cErr))
	}

	return err
}

func (w *fileWriter) Cancel(context.Context) error {
	if w.closed {
		return fmt.Errorf("vrootdriver: cancel %q: already closed", w.subPath)
	}

	w.cancelled = true
	w.closed = true
	_ = w.file.Close()

	if err := w.fsys.Remove(fsPath(w.subPath)); err != nil {
		return mapErr("remove", w.subPath, err)
	}

	return nil
}

func (w *fileWriter) Commit(context.Context) error {
	switch {
	case w.closed:
		return fmt.Errorf("vrootdriver: commit %q: already closed", w.subPath)
	case w.committed:
		return fmt.Errorf("vrootdriver: commit %q: already committed", w.subPath)
	case w.cancelled:
		return fmt.Errorf("vrootdriver: commit %q: already cancelled", w.subPath)
	}

	if err := w.flush(); err != nil {
		return err
	}

	w.committed = true

	return nil
}

func (w *fileWriter) flush() error {
	if err := w.bw.Flush(); err != nil {
		return mapErr("flush", w.subPath, err)
	}

	if err := w.file.Sync(); err != nil {
		return mapErr("sync", w.subPath, err)
	}

	return nil
}
