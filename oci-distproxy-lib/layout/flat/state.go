package flat

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"sync"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/ocidir"
)

// state holds the content of refset.json. The memory is the authority: the
// driver reads the file once and only writes it afterwards.
//
// A change builds the next set beside the current one, writes it and only
// then replaces the current set. A failed write therefore leaves memory
// and file as they were.
type state struct {
	// changeMu serializes the changes. mu guards set and encoded, and a
	// change holds it only to swap in the next set, so reads do not wait for
	// the write of refset.json. Only a holder of changeMu replaces set.
	changeMu sync.Mutex
	mu       sync.RWMutex
	set      ocidir.RefSet
	// encoded is the canonical encoding of set, which a change compares
	// with to skip a write that would not change the file content.
	encoded []byte
}

// loadState reads refset.json through inner. It is the only read of the
// file.
func loadState(
	ctx context.Context,
	inner storagedriver.StorageDriver,
) (*state, []error, error) {
	var set ocidir.RefSet

	b, err := inner.GetContent(ctx, refSetPath)

	switch {
	case err == nil:
		if err := json.Unmarshal(b, &set); err != nil {
			return nil, nil, fmt.Errorf("flat: load %s: %w", refSetPath, err)
		}
	case exportdriver.IsNotFound(err):
	default:
		return nil, nil, fmt.Errorf("flat: load %s: %w", refSetPath, err)
	}

	if set.Refs == nil {
		set.Refs = map[string]ocidir.RefSetEntry{}
	}

	encoded, err := encodeRefSet(set)
	if err != nil {
		return nil, nil, fmt.Errorf("flat: load %s: %w", refSetPath, err)
	}

	return &state{set: set, encoded: encoded}, set.Validate(), nil
}

// view calls f with the current set under the read lock. f must not keep or
// modify the set.
func (s *state) view(f func(set *ocidir.RefSet)) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	f(&s.set)
}

// update applies change to a copy of the current set and writes the copy to
// refset.json through inner. The copy becomes the current set only after the
// write succeeded. A change that leaves the encoding as it is writes nothing.
//
// change may modify every map and slice of the copy. It returns an error to
// abort the update.
func (s *state) update(
	ctx context.Context,
	inner storagedriver.StorageDriver,
	change func(next *ocidir.RefSet) error,
) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()

	// Holding changeMu, update reads set and encoded without mu, because
	// only a holder of changeMu replaces them.
	next := cloneRefSet(s.set)
	if err := change(&next); err != nil {
		return err
	}

	encoded, err := encodeRefSet(next)
	if err != nil {
		return fmt.Errorf("encode %s: %w", refSetPath, err)
	}

	if bytes.Equal(encoded, s.encoded) {
		return nil
	}

	if err := inner.PutContent(ctx, refSetPath, encoded); err != nil {
		return fmt.Errorf("write %s: %w", refSetPath, err)
	}

	s.mu.Lock()
	s.set = next
	s.encoded = encoded
	s.mu.Unlock()

	return nil
}

// encodeRefSet writes refset.json indented by two spaces with a final
// newline, so a person can read and diff it. The encoding of ocidir.RefSet
// is canonical, so equal sets give equal bytes.
func encodeRefSet(set ocidir.RefSet) ([]byte, error) {
	b, err := json.Marshal(set, jsontext.WithIndent("  "))
	if err != nil {
		return nil, err
	}

	return append(b, '\n'), nil
}

// cloneRefSet copies every map and slice that update lets a change modify.
// The entries and the unknown keys are shared, because no change modifies
// them in place.
func cloneRefSet(set ocidir.RefSet) ocidir.RefSet {
	out := ocidir.RefSet{
		Refs:    maps.Clone(set.Refs),
		Unknown: set.Unknown,
	}

	if set.Referrers != nil {
		out.Referrers = make(map[string]map[digest.Digest][]digest.Digest, len(set.Referrers))

		for name, subjects := range set.Referrers {
			c := make(map[digest.Digest][]digest.Digest, len(subjects))
			for subject, list := range subjects {
				c[subject] = slices.Clone(list)
			}

			out.Referrers[name] = c
		}
	}

	return out
}
