package flat_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/flat"
)

const (
	name      = "docker.io/library/ubuntu"
	otherName = "ghcr.io/owner/app"
)

// noListing is an inner driver that refuses List and Walk outside the
// upload directory and records every call it refuses.
type noListing struct {
	storagedriver.StorageDriver

	mu      sync.Mutex
	refused []string
}

var errListing = errors.New("listing refused")

func (d *noListing) List(ctx context.Context, p string) ([]string, error) {
	if strings.HasPrefix(p, "/.uploads/") {
		return d.StorageDriver.List(ctx, p)
	}

	d.refuse("List " + p)

	return nil, errListing
}

func (d *noListing) Walk(
	_ context.Context,
	p string,
	_ storagedriver.WalkFn,
	_ ...func(*storagedriver.WalkOptions),
) error {
	d.refuse("Walk " + p)
	return errListing
}

func (d *noListing) refuse(call string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.refused = append(d.refused, call)
}

// assertNoListing fails t when the driver has refused a call.
func (d *noListing) assertNoListing(t *testing.T) {
	t.Helper()

	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.refused) > 0 {
		t.Errorf("inner listings outside .uploads: %v", d.refused)
	}
}

// failingWrites is an inner driver whose writes fail while fail is set. It
// counts every write attempt per method and path, failed or not.
type failingWrites struct {
	storagedriver.StorageDriver

	mu       sync.Mutex
	fail     bool
	attempts map[string]int
}

var errWrite = errors.New("write refused")

func (d *failingWrites) setFail(fail bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.fail = fail
}

// attempt counts the write call and reports whether it must fail.
func (d *failingWrites) attempt(call string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.attempts == nil {
		d.attempts = map[string]int{}
	}

	d.attempts[call]++

	return d.fail
}

// count returns the attempts of call, such as "PutContent /refset.json".
func (d *failingWrites) count(call string) int {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.attempts[call]
}

// total returns the attempts of every write call.
func (d *failingWrites) total() int {
	d.mu.Lock()
	defer d.mu.Unlock()

	n := 0
	for _, c := range d.attempts {
		n += c
	}

	return n
}

func (d *failingWrites) PutContent(ctx context.Context, p string, content []byte) error {
	if d.attempt("PutContent " + p) {
		return errWrite
	}

	return d.StorageDriver.PutContent(ctx, p, content)
}

func (d *failingWrites) Writer(
	ctx context.Context,
	p string,
	appendMode bool,
) (storagedriver.FileWriter, error) {
	if d.attempt("Writer " + p) {
		return nil, errWrite
	}

	return d.StorageDriver.Writer(ctx, p, appendMode)
}

func (d *failingWrites) Move(ctx context.Context, source, dest string) error {
	if d.attempt("Move " + source + " " + dest) {
		return errWrite
	}

	return d.StorageDriver.Move(ctx, source, dest)
}

func (d *failingWrites) Delete(ctx context.Context, p string) error {
	if d.attempt("Delete " + p) {
		return errWrite
	}

	return d.StorageDriver.Delete(ctx, p)
}

func newInner(t *testing.T, dir string) storagedriver.StorageDriver {
	t.Helper()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	return vrootdriver.New(vroot.Widen(fsys))
}

// newDriver builds the driver on a fresh store behind an inner driver that
// refuses listings outside the upload directory.
func newDriver(t *testing.T) (storagedriver.StorageDriver, string) {
	t.Helper()

	dir := t.TempDir()

	return newDriverOn(t, dir), dir
}

func newDriverOn(t *testing.T, dir string) storagedriver.StorageDriver {
	t.Helper()

	inner := &noListing{StorageDriver: newInner(t, dir)}
	t.Cleanup(func() { inner.assertNoListing(t) })

	return mustNew(t, inner)
}

func mustNew(t *testing.T, inner storagedriver.StorageDriver) storagedriver.StorageDriver {
	t.Helper()

	d, warnings, err := flat.New(t.Context(), inner)
	if err != nil {
		t.Fatalf("flat.New: %v", err)
	}

	if len(warnings) > 0 {
		t.Fatalf("flat.New: warnings %v", warnings)
	}

	return d
}

func putBlob(t *testing.T, d storagedriver.StorageDriver, content []byte) {
	t.Helper()

	if err := d.PutContent(
		t.Context(),
		blobDataPath(digest.FromBytes(content)),
		content,
	); err != nil {
		t.Fatalf("PutContent blob: %v", err)
	}
}

func putLink(t *testing.T, d storagedriver.StorageDriver, p registrypath.Path, dgst digest.Digest) {
	t.Helper()

	if err := d.PutContent(t.Context(), p.String(), []byte(dgst)); err != nil {
		t.Fatalf("PutContent %s: %v", p, err)
	}
}

func blobDataPath(dgst digest.Digest) string {
	return registrypath.Path{Kind: registrypath.KindBlobData, Digest: dgst}.String()
}

func tagLink(repo, tag string) registrypath.Path {
	return registrypath.Path{Kind: registrypath.KindTagCurrentLink, Name: repo, Tag: tag}
}

func revisionLink(repo string, dgst digest.Digest) registrypath.Path {
	return registrypath.Path{Kind: registrypath.KindRevisionLink, Name: repo, Digest: dgst}
}

func layerLink(repo string, dgst digest.Digest) string {
	return registrypath.Path{Kind: registrypath.KindLayerLink, Name: repo, Digest: dgst}.String()
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}

	return string(b)
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func storeEntries(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}

	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}

	return out
}

// isBareNotFound matches the way the registry tests for a missing path: a
// type switch without unwrapping.
func isBareNotFound(err error) bool {
	return reflect.TypeOf(err) == reflect.TypeFor[storagedriver.PathNotFoundError]()
}
