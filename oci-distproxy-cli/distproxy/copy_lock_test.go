package distproxy

import (
	"path/filepath"
	"testing"
)

func TestCopyStartOrder(t *testing.T) {
	low, high := t.TempDir(), t.TempDir()
	if high < low {
		low, high = high, low
	}

	missing := filepath.Join(low, "absent")

	for _, tc := range []struct {
		name         string
		src, dest    copySide
		wantSrcFirst bool
	}{
		{
			"source sorts first",
			copySide{name: sourceSide, store: StoreConfig{Dir: low}},
			copySide{name: destinationSide, store: StoreConfig{Dir: high}},
			true,
		},
		{
			"destination sorts first",
			copySide{name: sourceSide, store: StoreConfig{Dir: high}},
			copySide{name: destinationSide, store: StoreConfig{Dir: low}},
			false,
		},
		{
			"destination missing",
			copySide{name: sourceSide, store: StoreConfig{Dir: high}},
			copySide{name: destinationSide, store: StoreConfig{Dir: missing}},
			true,
		},
		{
			"remote destination",
			copySide{name: sourceSide, store: StoreConfig{Dir: high}},
			copySide{name: destinationSide, remote: true},
			true,
		},
		{
			"tar source",
			copySide{name: sourceSide, store: StoreConfig{Tar: filepath.Join(high, "x.tar")}},
			copySide{name: destinationSide, store: StoreConfig{Dir: low}},
			true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, _ := copyStartOrder(&tc.src, &tc.dest)
			if (first == &tc.src) != tc.wantSrcFirst {
				t.Errorf("first = %s, want source first %v", first.name, tc.wantSrcFirst)
			}
		})
	}
}
