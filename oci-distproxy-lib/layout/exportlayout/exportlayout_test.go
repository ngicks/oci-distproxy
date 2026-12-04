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
	fsys, err := osfs.NewFs(t.TempDir())
	if err != nil {
		t.Fatalf("osfs.NewFs: %v", err)
	}

	inner := vrootdriver.New(vroot.Widen(fsys))

	got, err := exportlayout.New(inner, exportlayout.Registry)
	if err != nil || got != inner {
		t.Errorf("New(Registry) = %v, %v, want inner", got, err)
	}

	got, err = exportlayout.New(inner, exportlayout.ModifiedOci)
	if err != nil || got.Name() != "modified-oci" {
		t.Errorf("New(ModifiedOci) = %v, %v, want the modified-oci driver", got, err)
	}

	if _, err := exportlayout.New(inner, exportlayout.Flat); err == nil ||
		!strings.Contains(err.Error(), "not implemented") {
		t.Errorf("New(Flat): error %v, want one saying not implemented", err)
	}

	_, err = exportlayout.New(inner, "tarball")
	if err == nil {
		t.Fatal("New(tarball): want an error")
	}

	for _, want := range []string{"tarball", "registry", "modified-oci", "flat"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("New(tarball): error %q does not name %q", err, want)
		}
	}
}
