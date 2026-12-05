package stageddriver_test

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

const temp26 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

var (
	blob    = "/sha256_" + strings.Repeat("ab", 32)
	content = []byte("staged content")
)

func TestRouting(t *testing.T) {
	cases := []struct {
		path  string
		local bool
	}{
		{"/.uploads", true},
		{"/.uploads/docker.io/library/ubuntu/id/data", true},
		{"/.uploads/a/id/hashstates/sha256/0", true},
		{blob + "." + temp26 + ".tmp", true},
		{"/sha512_" + strings.Repeat("cd", 64) + ".234567ABCDEFGHIJKLMNOPQRST.tmp", true},
		{"/refset.json." + temp26 + ".tmp", true},
		{"/refset.json", false},
		{blob, false},
		{"/.uploadsx", false},
		{"/.uploadsx/a", false},
		{"/a/.uploads/b", false},
		{"/", false},
		{"/docker/registry/v2", false},
		{"/refs", false},
		{"/blobs", false},
		{blob + "." + temp26[:25] + ".tmp", false},
		{blob + "." + strings.ToLower(temp26) + ".tmp", false},
		{blob + ".ABCDEFGHIJKLMNOPQRSTUVWXY1.tmp", false},
		{blob + "." + temp26 + ".tmpx", false},
		{"/.uploads/../refset.json", false},
		{"/.uploads/.." + blob + "." + temp26 + ".tmp/..", false},
		{"/refs/../.uploads/a", true},
	}

	for _, tc := range cases {
		d, _, remote := newStaged(t)

		_, err := d.Stat(t.Context(), tc.path)
		if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); !ok {
			t.Errorf("Stat(%q): got %v, want PathNotFoundError", tc.path, err)
		}

		gotRemote := len(remote.take()) > 0
		if gotRemote == tc.local {
			t.Errorf("Stat(%q): remote called %v, want local %v", tc.path, gotRemote, tc.local)
		}
	}
}

func TestLocalPaths(t *testing.T) {
	d, local, remote := newStaged(t)
	ctx := t.Context()
	data := "/.uploads/repo/id/data"

	w, err := d.Writer(ctx, data, false)
	if err != nil {
		t.Fatalf("Writer: %v", err)
	}

	if _, err := w.Write(content); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := w.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := d.PutContent(ctx, "/.uploads/repo/id/startedat", []byte("now")); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	if got, err := local.GetContent(ctx, data); err != nil || !bytes.Equal(got, content) {
		t.Errorf("local %s: %q, %v", data, got, err)
	}

	if got, err := d.GetContent(ctx, "/.uploads/repo/id/startedat"); err != nil ||
		string(got) != "now" {
		t.Errorf("GetContent: %q, %v", got, err)
	}

	r, err := d.Reader(ctx, data, 7)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}

	if got, _ := io.ReadAll(r); !bytes.Equal(got, content[7:]) {
		t.Errorf("Reader: %q, want %q", got, content[7:])
	}

	_ = r.Close()

	children, err := d.List(ctx, "/.uploads/repo/id")
	if err != nil || !slices.Equal(children, []string{
		"/.uploads/repo/id/data", "/.uploads/repo/id/startedat",
	}) {
		t.Errorf("List: %v, %v", children, err)
	}

	var walked []string

	err = d.Walk(ctx, "/.uploads", func(fi storagedriver.FileInfo) error {
		walked = append(walked, fi.Path())
		return nil
	})
	if err != nil || len(walked) == 0 {
		t.Errorf("Walk: %v, %v", walked, err)
	}

	moved := "/.uploads/repo/id/moved"
	if err := d.Move(ctx, data, moved); err != nil {
		t.Fatalf("Move local to local: %v", err)
	}

	if err := d.Delete(ctx, "/.uploads/repo"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := local.Stat(ctx, "/.uploads/repo"); err == nil {
		t.Errorf("/.uploads/repo exists after Delete")
	}

	if calls := remote.take(); len(calls) != 0 {
		t.Errorf("local paths called the remote: %v", calls)
	}
}

func TestRemotePaths(t *testing.T) {
	d, local, remote := newStaged(t)
	ctx := t.Context()

	if err := d.PutContent(ctx, "/refset.json", content); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	if got, err := d.GetContent(ctx, "/refset.json"); err != nil || !bytes.Equal(got, content) {
		t.Errorf("GetContent: %q, %v", got, err)
	}

	r, err := d.Reader(ctx, "/refset.json", 7)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}

	if got, _ := io.ReadAll(r); !bytes.Equal(got, content[7:]) {
		t.Errorf("Reader: %q, want %q", got, content[7:])
	}

	_ = r.Close()

	if fi, err := d.Stat(ctx, "/refset.json"); err != nil || fi.Size() != int64(len(content)) {
		t.Errorf("Stat: %v, %v", fi, err)
	}

	want := []call{
		{"PutContent", "/refset.json"},
		{"GetContent", "/refset.json"},
		{"Reader", "/refset.json"},
		{"Stat", "/refset.json"},
	}
	if got := remote.take(); !slices.Equal(got, want) {
		t.Errorf("remote calls %v, want %v", got, want)
	}

	if _, err := local.Stat(ctx, "/refset.json"); err == nil {
		t.Errorf("remote content reached the local driver")
	}
}

func TestRemoteUnsupported(t *testing.T) {
	d, local, remote := newStaged(t)
	ctx := t.Context()

	if err := local.PutContent(ctx, "/.uploads/r/id/data", content); err != nil {
		t.Fatal(err)
	}

	_, writerErr := d.Writer(ctx, blob, false)

	for op, err := range map[string]error{
		"open writer": writerErr,
		"delete":      d.Delete(ctx, blob),
		"move":        d.Move(ctx, blob, "/.uploads/r/id/data"),
	} {
		if !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), op) ||
			!strings.Contains(err.Error(), blob) {
			t.Errorf("%s: got %v, want errors.ErrUnsupported naming the operation and path",
				op, err)
		}
	}

	_, listErr := d.List(ctx, "/")
	walkErr := d.Walk(ctx, "/", func(storagedriver.FileInfo) error { return nil })

	for op, err := range map[string]error{"list": listErr, "walk": walkErr} {
		if e, ok := errors.AsType[storagedriver.ErrUnsupportedMethod](err); !ok ||
			e.DriverName != "staged" {
			t.Errorf("%s: got %v, want ErrUnsupportedMethod of staged", op, err)
		}
	}

	if u, err := d.RedirectURL(httptest.NewRequest("GET", "/", nil), blob); u != "" ||
		err != nil {
		t.Errorf("RedirectURL: %q, %v", u, err)
	}

	if d.Name() != "staged" {
		t.Errorf("Name: %q", d.Name())
	}

	if calls := remote.take(); len(calls) != 0 {
		t.Errorf("unsupported calls reached the remote: %v", calls)
	}
}

func TestMoveLocalToRemote(t *testing.T) {
	d, local, remote := newStaged(t)
	ctx := t.Context()
	data := "/.uploads/r/id/data"

	if err := local.PutContent(ctx, data, content); err != nil {
		t.Fatal(err)
	}

	if err := d.Move(ctx, data, blob); err != nil {
		t.Fatalf("Move: %v", err)
	}

	if got, ok := remote.file(blob); !ok || !bytes.Equal(got, content) {
		t.Errorf("remote %s: %q (%v), want %q", blob, got, ok, content)
	}

	if got := remote.take(); !slices.Equal(got, []call{{"PutFile", blob}}) {
		t.Errorf("remote calls %v, want one PutFile", got)
	}

	if _, err := local.Stat(ctx, data); err == nil {
		t.Errorf("%s exists after Move", data)
	}

	err := d.Move(ctx, data, blob)
	if _, ok := errors.AsType[storagedriver.PathNotFoundError](err); !ok {
		t.Errorf("Move of a missing source: got %v, want PathNotFoundError", err)
	}
}

func TestMoveLocalToRemoteKeepsSourceOnFailure(t *testing.T) {
	d, local, remote := newStaged(t)
	ctx := t.Context()
	data := "/.uploads/r/id/data"
	remote.putErr = errors.New("put refused")

	if err := local.PutContent(ctx, data, content); err != nil {
		t.Fatal(err)
	}

	err := d.Move(ctx, data, blob)
	if !errors.Is(err, remote.putErr) || !strings.Contains(err.Error(), data) {
		t.Errorf("Move: got %v, want the PUT error naming the source", err)
	}

	if got, err := local.GetContent(ctx, data); err != nil || !bytes.Equal(got, content) {
		t.Errorf("source after a failed Move: %q, %v", got, err)
	}
}
