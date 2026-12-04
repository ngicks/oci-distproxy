package exportlayout_test

import (
	"strings"
	"testing"

	"github.com/ngicks/go-fsys-helper/vroot"
	"github.com/ngicks/go-fsys-helper/vroot/osfs"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

func TestNew(t *testing.T) {
	dir := t.TempDir()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	inner := vrootdriver.New(vroot.Widen(fsys))

	got, warnings, err := exportlayout.New(t.Context(), inner, exportlayout.Registry)
	if err != nil || got != inner || warnings != nil {
		t.Errorf("New(Registry) = %v, %v, %v, want inner", got, warnings, err)
	}

	for layout, name := range map[exportlayout.Layout]string{
		exportlayout.ModifiedOci: "modified-oci",
		exportlayout.Flat:        "flat",
	} {
		got, warnings, err := exportlayout.New(t.Context(), inner, layout)
		if err != nil || warnings != nil || got.Name() != name {
			t.Errorf("New(%s) = %v, %v, %v, want the %s driver", layout, got, warnings, err, name)
		}
	}

	_, _, err = exportlayout.New(t.Context(), inner, "tarball")
	if err == nil {
		t.Fatal("New(tarball): want an error")
	}

	for _, want := range []string{"tarball", "registry", "modified-oci", "flat"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("New(tarball): error %q does not name %q", err, want)
		}
	}
}

func TestNewFlatBrokenStore(t *testing.T) {
	dir := t.TempDir()

	fsys, err := osfs.NewFs(dir)
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	inner := vrootdriver.New(vroot.Widen(fsys))
	if err := inner.PutContent(t.Context(), "/refset.json", []byte("{")); err != nil {
		t.Fatalf("PutContent: %v", err)
	}

	_, _, err = exportlayout.New(t.Context(), inner, exportlayout.Flat)
	if err == nil || !strings.Contains(err.Error(), "flat") ||
		!strings.Contains(err.Error(), "refset.json") {
		t.Errorf(
			"New(Flat) on a broken refset.json: %v, want an error naming flat and refset.json",
			err,
		)
	}
}
