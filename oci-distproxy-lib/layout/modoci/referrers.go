package modoci

import (
	"context"
	"slices"

	"github.com/opencontainers/go-digest"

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

	var out []string

	for _, dgst := range dgsts {
		c := rp.Path{Name: p.Name, Subject: p.Subject}

		switch p.Kind {
		case rp.KindReferrers:
			c.Kind, c.Alg = rp.KindReferrerSubjectAlg, dgst.Algorithm()
		case rp.KindReferrerSubjectAlg:
			if dgst.Algorithm() != p.Alg {
				continue
			}

			c.Kind, c.Subject = rp.KindReferrerSubject, dgst
		case rp.KindReferrerSubject:
			c.Kind, c.Alg = rp.KindReferrerAlg, dgst.Algorithm()
		default:
			if dgst.Algorithm() != p.Alg {
				continue
			}

			c.Kind, c.Digest = rp.KindReferrerDir, dgst
		}

		out = append(out, c.String())
	}

	slices.Sort(out)
	out = slices.Compact(out)

	// The algorithm directories exist in the registry layout only while
	// they hold an entry.
	if len(out) == 0 && (p.Kind == rp.KindReferrerSubjectAlg || p.Kind == rp.KindReferrerAlg) {
		return nil, d.notFound(p)
	}

	return out, nil
}
