package server_test

import (
	"context"
	"slices"
	"sync"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

// recordingDriver reports to rec every path that a call changes: the path
// of PutContent, Writer and Delete, and both paths of Move.
type recordingDriver struct {
	storagedriver.StorageDriver
	rec *callRecorder
}

func (d *recordingDriver) PutContent(ctx context.Context, p string, content []byte) error {
	d.rec.add(p)

	return d.StorageDriver.PutContent(ctx, p, content)
}

func (d *recordingDriver) Writer(
	ctx context.Context,
	p string,
	append bool,
) (storagedriver.FileWriter, error) {
	d.rec.add(p)

	return d.StorageDriver.Writer(ctx, p, append)
}

func (d *recordingDriver) Move(ctx context.Context, source, dest string) error {
	d.rec.add(source, dest)

	return d.StorageDriver.Move(ctx, source, dest)
}

func (d *recordingDriver) Delete(ctx context.Context, p string) error {
	d.rec.add(p)

	return d.StorageDriver.Delete(ctx, p)
}

type callRecorder struct {
	mu    sync.Mutex
	found []string
}

func (r *callRecorder) add(paths ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.found = append(r.found, paths...)
}

func (r *callRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.found = nil
}

func (r *callRecorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.found)
}
