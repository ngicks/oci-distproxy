package writeonce_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/vrootdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/writeonce"
)

// TestPutContentSelfLayerLink checks the repeated alias link write of an
// upload by a non-canonical digest onto an export layout, which reads the
// link as its own digest.
func TestPutContentSelfLayerLink(t *testing.T) {
	ctx := t.Context()
	inner := vrootdriver.New(newOsFs(t))
	d := writeonce.NewDriver(inner)
	alias := "sha512:" + strings.Repeat("ab", 64)
	link := repoDir + "/_layers/sha512/" + strings.Repeat("ab", 64) + "/link"
	other := repoDir + "/_layers/sha256/" + strings.Repeat("ab", 32) + "/link"
	canonical := "sha256:" + strings.Repeat("ab", 32)

	putContent(t, inner, link, alias)
	putContent(t, inner, other, canonical)

	if err := d.PutContent(ctx, link, []byte("sha256:"+strings.Repeat("ef", 32))); err != nil {
		t.Errorf("PutContent onto a link of its own digest: %v", err)
	}

	assertContent(t, inner, link, alias)

	err := d.PutContent(ctx, other, []byte("sha256:"+strings.Repeat("ef", 32)))
	if !errors.Is(err, writeonce.ErrExists) {
		t.Errorf("PutContent onto a canonical link of its own digest: error %v, want ErrExists",
			err)
	}
}
