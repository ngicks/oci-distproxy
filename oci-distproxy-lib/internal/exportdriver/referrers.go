package exportdriver

import (
	"slices"

	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// ReferrerChildren synthesizes the entries of the referrers directory p of
// the registry layout, sorted and without duplicates. dgsts are the subject
// digests of the repository when p is the referrers directory or a subject
// algorithm directory, and the referrer digests of the subject otherwise.
func ReferrerChildren(p rp.Path, dgsts []digest.Digest) []string {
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

	return slices.Compact(out)
}
