package modoci

import (
	"context"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// listReferrers synthesizes the <alg>/<hex> directory levels of the
// referrers index of the registry layout. The layout names subjects and
// referrers by encodeDigest in one level each.
func (d *driver) listReferrers(ctx context.Context, p rp.Path) ([]string, error) {
	lp := referrersDir(p.Name)
	if p.Kind == rp.KindReferrerSubject || p.Kind == rp.KindReferrerAlg {
		lp = subjectDir(p.Name, p.Subject)
	}

	var dgsts []digest.Digest

	_, err := d.listInner(ctx, p, lp, func(name string) (string, error) {
		if dgst, ok := decodeDigest(name); ok {
			dgsts = append(dgsts, dgst)
		}

		return "", nil
	})
	if err != nil {
		return nil, err
	}

	out := exportdriver.ReferrerChildren(p, dgsts)

	// The algorithm directories exist in the registry layout only while
	// they hold an entry.
	if len(out) == 0 && (p.Kind == rp.KindReferrerSubjectAlg || p.Kind == rp.KindReferrerAlg) {
		return nil, d.base.NotFound(p)
	}

	return out, nil
}
