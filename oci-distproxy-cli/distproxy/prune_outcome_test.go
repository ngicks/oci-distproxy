package distproxy

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

func TestApplyOutcome(t *testing.T) {
	const location = `store directory "/s"`

	refused := fmt.Errorf("%w: blob %q: not a pool blob path", prune.ErrRefused, "/x")
	failed := errors.New("prune: delete /sha256_aa: permission denied")

	for _, tc := range []struct {
		name        string
		err         error
		want        PruneOutcome
		wantText    string
		notWantText string
	}{
		{"removed", nil, PruneRemoved, "", ""},
		{"refused", refused, PruneReported, location + ": nothing changed: ", "incomplete"},
		{"failed", failed, PruneIncomplete, location + ": removal incomplete: ", "nothing changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyOutcome(location, tc.err)
			if got != tc.want {
				t.Errorf("outcome = %v, want %v", got, tc.want)
			}

			if tc.err == nil {
				if err != nil {
					t.Errorf("error = %v, want nil", err)
				}

				return
			}

			if !errors.Is(err, tc.err) || !strings.Contains(err.Error(), tc.wantText) ||
				strings.Contains(err.Error(), tc.notWantText) {
				t.Errorf("error = %v, want it to wrap %v and name %q", err, tc.err, tc.wantText)
			}
		})
	}
}

// TestPruneSweepsEmptyUploads checks that a store with nothing to remove
// keeps the empty directories finished uploads leave until Prune runs with
// yes.
func TestPruneSweepsEmptyUploads(t *testing.T) {
	for layout := range blobPaths {
		t.Run(layout, func(t *testing.T) {
			dir := pushedStore(t, layout)
			uploads := filepath.Join(dir, ".uploads")

			if fi, err := os.Stat(uploads); err != nil || !fi.IsDir() {
				t.Fatalf("stat .uploads after a push: %v, want a directory", err)
			}

			cfg := StoreConfig{Dir: dir, Layout: layout}
			before := listTree(t, dir)

			res, err := Prune(t.Context(), cfg, false, nil)
			if err != nil || !reflect.DeepEqual(res, PruneResult{}) {
				t.Fatalf("Prune = %+v, %v, want an empty plan reported", res, err)
			}

			if !maps.Equal(listTree(t, dir), before) {
				t.Error("Prune without yes changed the store")
			}

			res, err = Prune(t.Context(), cfg, true, nil)
			if err != nil || !reflect.DeepEqual(res.Plan, prune.Plan{}) {
				t.Fatalf("Prune with yes = %+v, %v, want an empty plan", res, err)
			}

			if _, err := os.Stat(uploads); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stat .uploads after Prune with yes: %v, want it gone", err)
			}

			assertServesTestImage(t, dir, layout)
		})
	}
}
