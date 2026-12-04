package flat

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// readReferrerLink returns the referrer digest of a referrer link that the
// set holds.
func (d *driver) readReferrerLink(p rp.Path) ([]byte, error) {
	if !d.referrerExists(p) {
		return nil, d.base.NotFound(p)
	}

	return []byte(p.Digest.String()), nil
}

// writeReferrerLink records the referrer of a referrer link. The lists of
// the set stay sorted without duplicates.
func (d *driver) writeReferrerLink(ctx context.Context, p rp.Path, content []byte) error {
	op := fmt.Sprintf("add referrer %s of %s@%s", p.Digest, p.Name, p.Subject)

	dgst, err := digest.Parse(string(content))
	if err != nil {
		return fmt.Errorf("flat: %s: link content: %w", op, err)
	}

	if dgst != p.Digest {
		return fmt.Errorf("flat: %s: link content names %s", op, dgst)
	}

	err = d.state.update(ctx, d.inner, func(next *ocidir.RefSet) error {
		if next.Referrers == nil {
			next.Referrers = map[string]map[digest.Digest][]digest.Digest{}
		}

		subjects := next.Referrers[p.Name]
		if subjects == nil {
			subjects = map[digest.Digest][]digest.Digest{}
			next.Referrers[p.Name] = subjects
		}

		list := subjects[p.Subject]
		if i, found := slices.BinarySearch(list, p.Digest); !found {
			subjects[p.Subject] = slices.Insert(list, i, p.Digest)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("flat: %s: %w", op, err)
	}

	return nil
}

// deleteReferrers removes the referrers below the referrers directory p of
// the registry layout: one referrer, every referrer of a subject or every
// referrer of a repository. Emptied lists and maps go as well, so the set
// keeps no empty entry.
func (d *driver) deleteReferrers(ctx context.Context, p rp.Path) error {
	err := d.state.update(ctx, d.inner, func(next *ocidir.RefSet) error {
		subjects, ok := next.Referrers[p.Name]
		if !ok {
			return errMissing
		}

		switch p.Kind {
		case rp.KindReferrers:
			clear(subjects)
		case rp.KindReferrerSubject:
			if _, ok := subjects[p.Subject]; !ok {
				return errMissing
			}

			delete(subjects, p.Subject)
		default:
			list := subjects[p.Subject]

			i, found := slices.BinarySearch(list, p.Digest)
			if !found {
				return errMissing
			}

			subjects[p.Subject] = slices.Delete(list, i, i+1)
			if len(subjects[p.Subject]) == 0 {
				delete(subjects, p.Subject)
			}
		}

		if len(subjects) == 0 {
			delete(next.Referrers, p.Name)
		}

		if len(next.Referrers) == 0 {
			next.Referrers = nil
		}

		return nil
	})

	return d.updateError(p, "delete "+p.String(), err)
}

// listReferrers synthesizes the <alg>/<hex> directory levels of the
// referrers index of the registry layout from the set.
func (d *driver) listReferrers(p rp.Path) ([]string, error) {
	var dgsts []digest.Digest

	d.state.view(func(set *ocidir.RefSet) {
		subjects := set.Referrers[p.Name]

		switch p.Kind {
		case rp.KindReferrers, rp.KindReferrerSubjectAlg:
			dgsts = slices.Collect(maps.Keys(subjects))
		default:
			dgsts = slices.Clone(subjects[p.Subject])
		}
	})

	out := exportdriver.ReferrerChildren(p, dgsts)

	// Each directory exists in the registry layout only while it holds an
	// entry.
	if len(out) == 0 {
		return nil, d.base.NotFound(p)
	}

	return out, nil
}

func (d *driver) referrerExists(p rp.Path) bool {
	var found bool

	d.state.view(func(set *ocidir.RefSet) {
		_, found = slices.BinarySearch(set.Referrers[p.Name][p.Subject], p.Digest)
	})

	return found
}
