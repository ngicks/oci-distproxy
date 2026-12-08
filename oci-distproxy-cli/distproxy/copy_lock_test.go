//go:build linux || darwin

package distproxy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCopySideStartLockNoWait(t *testing.T) {
	dir := t.TempDir()
	holdStoreLock(t, dir, syscall.LOCK_SH)

	side := &copySide{
		name: destinationSide, flag: "dest", store: StoreConfig{Dir: dir, Layout: "registry"},
	}
	stderr := newNoteWriter()

	err := side.start(testDeadline(t), DefaultConfig(), stderr, true)
	if !errors.Is(err, errStoreLocked) || side.sess != nil {
		t.Errorf("start without a wait = %v, want %v", err, errStoreLocked)
	}

	if got := stderr.String(); got != "" {
		t.Errorf("stderr = %q, want no note", got)
	}
}

func TestCopyStartOrder(t *testing.T) {
	low, high := t.TempDir(), t.TempDir()
	if high < low {
		low, high = high, low
	}

	missing := filepath.Join(low, "absent")

	for _, tc := range []struct {
		name            string
		src, dest       copySide
		wantSrcFirst    bool
		wantDestMissing bool
	}{
		{
			"source sorts first",
			copySide{name: sourceSide, store: StoreConfig{Dir: low}},
			copySide{name: destinationSide, store: StoreConfig{Dir: high}},
			true, false,
		},
		{
			"destination sorts first",
			copySide{name: sourceSide, store: StoreConfig{Dir: high}},
			copySide{name: destinationSide, store: StoreConfig{Dir: low}},
			false, false,
		},
		{
			"destination missing",
			copySide{name: sourceSide, store: StoreConfig{Dir: high}},
			copySide{name: destinationSide, store: StoreConfig{Dir: missing}},
			true, true,
		},
		{
			"remote destination",
			copySide{name: sourceSide, store: StoreConfig{Dir: high}},
			copySide{name: destinationSide, remote: true},
			true, false,
		},
		{
			"tar source",
			copySide{name: sourceSide, store: StoreConfig{Tar: filepath.Join(high, "x.tar")}},
			copySide{name: destinationSide, store: StoreConfig{Dir: low}},
			true, false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, _, destMissing := copyStartOrder(&tc.src, &tc.dest)
			if (first == &tc.src) != tc.wantSrcFirst || destMissing != tc.wantDestMissing {
				t.Errorf("first = %s, destMissing = %v; want source first %v, destMissing %v",
					first.name, destMissing, tc.wantSrcFirst, tc.wantDestMissing)
			}
		})
	}
}

// TestStartCopySidesNewDestinationTaken lets another holder take the lock of
// a new destination directory between its creation and the lock of the copy.
// The destination sorts before the source, so the copy must not wait for it
// while it holds the source. It starts both sides again in order.
func TestStartCopySidesNewDestinationTaken(t *testing.T) {
	base := t.TempDir()
	srcDir := filepath.Join(base, "b-src")
	destDir := filepath.Join(base, "a-dest")

	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srcHolder := holdStoreLock(t, srcDir, syscall.LOCK_EX)

	src, dest, err := copySides(Config{Copy: CopyConfig{
		Src:  StoreConfig{Dir: srcDir, Layout: "registry"},
		Dest: StoreConfig{Dir: destDir, Layout: "registry"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	stderr := newLineWriter()
	done := make(chan error, 1)

	go func() {
		done <- startCopySides(testDeadline(t), DefaultConfig(), stderr, &src, &dest)
	}()

	stderr.waitLine(t, srcDir)

	// The copy found the destination missing before it waited for the
	// source.
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}

	destHolder := holdStoreLock(t, destDir, syscall.LOCK_SH)

	if err := srcHolder.Close(); err != nil {
		t.Fatal(err)
	}

	stderr.waitLine(t, destDir)

	if err := probeStoreLock(t, srcDir, syscall.LOCK_EX); err != nil {
		t.Errorf("exclusive probe of the source while the copy waits for the destination = %v",
			err)
	}

	if err := destHolder.Close(); err != nil {
		t.Fatal(err)
	}

	if err := <-done; err != nil {
		t.Fatalf("startCopySides = %v", err)
	}

	for _, side := range []*copySide{&dest, &src} {
		if side.sess == nil {
			t.Errorf("%s has no session", side.name)
		}

		if err := side.close(); err != nil {
			t.Error(err)
		}
	}

	if n := strings.Count(stderr.String(), "note: "); n != 2 {
		t.Errorf("stderr = %q, want one note for each directory", stderr.String())
	}
}
