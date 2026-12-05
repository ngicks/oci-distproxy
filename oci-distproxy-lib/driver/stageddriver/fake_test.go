package stageddriver_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/stageddriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
)

// call is one method call on the fake remote.
type call struct {
	method string
	path   string
}

// fakeRemote keeps files in memory and records every call. Its unsupported
// methods return errUnexpected, which the tests never expect to see.
type fakeRemote struct {
	mu     sync.Mutex
	files  map[string][]byte
	calls  []call
	putErr error
}

var errUnexpected = errors.New("fake remote: unexpected call")

func newFakeRemote() *fakeRemote {
	return &fakeRemote{files: map[string][]byte{}}
}

func (f *fakeRemote) record(method, p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, call{method, p})
}

func (f *fakeRemote) take() []call {
	f.mu.Lock()
	defer f.mu.Unlock()

	c := f.calls
	f.calls = nil

	return c
}

func (f *fakeRemote) file(p string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	b, ok := f.files[p]

	return b, ok
}

func (f *fakeRemote) Name() string { return "fake" }

func (f *fakeRemote) GetContent(_ context.Context, p string) ([]byte, error) {
	f.record("GetContent", p)

	b, ok := f.file(p)
	if !ok {
		return nil, storagedriver.PathNotFoundError{Path: p, DriverName: "fake"}
	}

	return b, nil
}

func (f *fakeRemote) PutContent(_ context.Context, p string, content []byte) error {
	f.record("PutContent", p)

	f.mu.Lock()
	defer f.mu.Unlock()

	f.files[p] = bytes.Clone(content)

	return nil
}

func (f *fakeRemote) PutFile(_ context.Context, p string, r io.Reader, size int64) error {
	f.record("PutFile", p)

	if f.putErr != nil {
		return f.putErr
	}

	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	if int64(len(b)) != size {
		return errors.New("fake remote: size does not match the content")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.files[p] = b

	return nil
}

func (f *fakeRemote) Reader(_ context.Context, p string, offset int64) (io.ReadCloser, error) {
	f.record("Reader", p)

	b, ok := f.file(p)
	if !ok {
		return nil, storagedriver.PathNotFoundError{Path: p, DriverName: "fake"}
	}

	return io.NopCloser(bytes.NewReader(b[offset:])), nil
}

func (f *fakeRemote) Writer(context.Context, string, bool) (storagedriver.FileWriter, error) {
	return nil, errUnexpected
}

func (f *fakeRemote) Stat(_ context.Context, p string) (storagedriver.FileInfo, error) {
	f.record("Stat", p)

	b, ok := f.file(p)
	if !ok {
		return nil, storagedriver.PathNotFoundError{Path: p, DriverName: "fake"}
	}

	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path: p,
		Size: int64(len(b)),
	}}, nil
}

func (f *fakeRemote) List(context.Context, string) ([]string, error) {
	return nil, errUnexpected
}

func (f *fakeRemote) Move(context.Context, string, string) error {
	return errUnexpected
}

func (f *fakeRemote) Delete(context.Context, string) error {
	return errUnexpected
}

func (f *fakeRemote) RedirectURL(*http.Request, string) (string, error) {
	return "", errUnexpected
}

func (f *fakeRemote) Walk(
	context.Context,
	string,
	storagedriver.WalkFn,
	...func(*storagedriver.WalkOptions),
) error {
	return errUnexpected
}

// newStaged returns the staged driver over a local directory and a fake
// remote.
func newStaged(
	t *testing.T,
) (storagedriver.StorageDriver, storagedriver.StorageDriver, *fakeRemote) {
	t.Helper()

	fsys, err := osfs.NewFs(t.TempDir())
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	local := vrootdriver.New(vroot.Widen(fsys))
	remote := newFakeRemote()

	return stageddriver.New(local, remote), local, remote
}
