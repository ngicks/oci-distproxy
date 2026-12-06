package ocidir

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/opencontainers/go-digest"
)

// ErrUnknownKey marks a warning of Validate about a top-level key of
// refset.json that this version does not know.
var ErrUnknownKey = errors.New("ocidir: unknown key in refset.json")

// RefSet is the content of refset.json.
//
// Its JSON form is canonical whatever the encoder options: object keys are
// sorted, referrer lists are sorted without duplicates, and empty referrer
// maps and lists are left out. Equal sets therefore encode to equal bytes.
//
// Decoding checks every ref key, every digest and the single descriptor of
// every entry, and names the ref in the error. Unknown top-level keys are
// kept in Unknown and encoded again, so an older binary does not destroy
// what a newer one wrote. Their values pass through map[string]any, so a
// number beyond the precision of float64 comes back rounded.
type RefSet struct {
	Refs map[string]RefSetEntry `json:"refs"`
	// Referrers maps a repository name and a subject digest to referrer digests.
	Referrers map[string]map[digest.Digest][]digest.Digest `json:"referrers,omitzero"`
	Unknown   map[string]any                               `json:",embed"`
}

// RefSetEntry holds one OciDir and picks its version on decode.
type RefSetEntry struct {
	Dir OciDir
}

// Validate reports unknown top-level keys as warnings.
func (s RefSet) Validate() []error {
	var warnings []error

	for _, key := range slices.Sorted(maps.Keys(s.Unknown)) {
		warnings = append(warnings, fmt.Errorf("%w: %q", ErrUnknownKey, key))
	}

	return warnings
}

// MarshalJSONTo writes the canonical form of s.
func (s RefSet) MarshalJSONTo(enc *jsontext.Encoder) error {
	type plain RefSet

	p := plain(s)
	p.Referrers = normalizeReferrers(s.Referrers)

	return json.MarshalEncode(enc, p, json.Deterministic(true))
}

// UnmarshalJSONFrom decodes and checks a refset.json.
//
// The refs are decoded as raw values first and each with Decode afterwards,
// so an error names the ref key instead of an escaped JSON pointer.
func (s *RefSet) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw rawRefSet
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return fmt.Errorf("ocidir: decode refset.json: %w", err)
	}

	refs := make(map[string]RefSetEntry, len(raw.Refs))

	for _, key := range slices.Sorted(maps.Keys(raw.Refs)) {
		entry, err := decodeEntry(key, raw.Refs[key])
		if err != nil {
			return err
		}

		refs[key] = entry
	}

	if err := validateReferrers(raw.Referrers); err != nil {
		return err
	}

	*s = RefSet{
		Refs:      refs,
		Referrers: normalizeReferrers(raw.Referrers),
		Unknown:   raw.Unknown,
	}

	return nil
}

// MarshalJSONTo writes the entry as the folded layout directory itself, with
// sorted keys in every map such as the annotations.
func (e RefSetEntry) MarshalJSONTo(enc *jsontext.Encoder) error {
	if e.Dir == nil {
		return errors.New("ocidir: refset entry without a layout directory")
	}

	return json.MarshalEncode(enc, e.Dir, json.Deterministic(true))
}

// UnmarshalJSONFrom picks the type of the entry with Decode.
func (e *RefSetEntry) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	v, err := dec.ReadValue()
	if err != nil {
		return err
	}

	dir, err := Decode(v)
	if err != nil {
		return err
	}

	e.Dir = dir

	return nil
}

type rawRefSet struct {
	Refs      map[string]jsontext.Value                    `json:"refs"`
	Referrers map[string]map[digest.Digest][]digest.Digest `json:"referrers"`
	Unknown   map[string]any                               `json:",embed"`
}

// decodeEntry decodes the entry of the ref key and checks that it describes
// the ref.
func decodeEntry(key string, raw jsontext.Value) (RefSetEntry, error) {
	r, err := ParseRef(key)
	if err != nil {
		return RefSetEntry{}, fmt.Errorf("ocidir: refset.json: %w", err)
	}

	dir, err := Decode(raw)
	if err != nil {
		return RefSetEntry{}, fmt.Errorf("ocidir: refset.json: ref %s: %w", key, err)
	}

	desc, err := dir.Descriptor()
	if err != nil {
		return RefSetEntry{}, fmt.Errorf("ocidir: refset.json: ref %s: %w", key, err)
	}

	if err := desc.Digest.Validate(); err != nil {
		return RefSetEntry{}, fmt.Errorf(
			"ocidir: refset.json: ref %s: descriptor digest %q: %w", key, desc.Digest, err,
		)
	}

	if r.Digest != "" && desc.Digest != r.Digest {
		return RefSetEntry{}, fmt.Errorf(
			"ocidir: refset.json: ref %s: descriptor points at %s", key, desc.Digest,
		)
	}

	return RefSetEntry{Dir: dir}, nil
}

func validateReferrers(referrers map[string]map[digest.Digest][]digest.Digest) error {
	for _, name := range slices.Sorted(maps.Keys(referrers)) {
		if err := validateName(name); err != nil {
			return fmt.Errorf("ocidir: refset.json: referrers: %w", err)
		}

		for subject, list := range referrers[name] {
			if err := subject.Validate(); err != nil {
				return fmt.Errorf(
					"ocidir: refset.json: referrers of %s: subject %q: %w", name, subject, err,
				)
			}

			for _, r := range list {
				if err := r.Validate(); err != nil {
					return fmt.Errorf(
						"ocidir: refset.json: referrers of %s@%s: referrer %q: %w",
						name, subject, r, err,
					)
				}
			}
		}
	}

	return nil
}

// normalizeReferrers returns a copy of referrers with sorted lists without
// duplicates, and without empty lists and maps. It returns nil when nothing
// is left, which omitzero leaves out of the encoding.
func normalizeReferrers(
	referrers map[string]map[digest.Digest][]digest.Digest,
) map[string]map[digest.Digest][]digest.Digest {
	var out map[string]map[digest.Digest][]digest.Digest

	for name, subjects := range referrers {
		var outSubjects map[digest.Digest][]digest.Digest

		for subject, list := range subjects {
			if len(list) == 0 {
				continue
			}

			sorted := slices.Compact(slices.Sorted(slices.Values(list)))

			if outSubjects == nil {
				outSubjects = map[digest.Digest][]digest.Digest{}
			}

			outSubjects[subject] = sorted
		}

		if outSubjects == nil {
			continue
		}

		if out == nil {
			out = map[string]map[digest.Digest][]digest.Digest{}
		}

		out[name] = outSubjects
	}

	return out
}
