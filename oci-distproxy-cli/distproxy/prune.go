package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/prune"
)

// PruneOutcome tells what Prune did with the plan.
type PruneOutcome int

const (
	// PruneReported lists the plan and changes nothing.
	PruneReported PruneOutcome = iota
	// PruneRemoved removed every file of the plan.
	PruneRemoved
	// PruneIncomplete tried to remove the files of the plan and failed for
	// some of them. Prune returns the failures as its error.
	PruneIncomplete
)

// PruneResult is the plan of a Prune run and what became of it.
type PruneResult struct {
	Plan    prune.Plan
	Outcome PruneOutcome
}

// Prune lists what an interrupted push left in the store directory or the
// s3 store cfg locates, and removes it when yes is true.
//
// Prune takes only a store of the layout modified-oci or flat. It refuses
// a tar, url or ssh store, the registry layout, a missing directory and a store
// that holds another layout. No server may run on the store
// while Prune runs. A server keeps its push bookkeeping in memory, so a blob
// it has just received looks floating.
//
// With yes, Prune also removes the empty directories below .uploads that
// finished uploads leave, even when the plan lists nothing. The report does
// not list them, because they hold no data.
//
// The result carries the plan whenever Prune got as far as making one. On
// an error the outcome is PruneIncomplete when files may have been removed,
// and PruneReported when nothing was changed.
//
// Prune holds the exclusive lock of a store directory while it runs. The
// note about a wait for the lock goes to stderr, and nil discards it.
func Prune(
	ctx context.Context,
	cfg StoreConfig,
	yes bool,
	stderr io.Writer,
) (res PruneResult, err error) {
	s, err := openPruneStore(ctx, cfg, stderr)
	if err != nil {
		return PruneResult{}, fmt.Errorf("prune: %w", err)
	}

	defer func() {
		if cerr := s.close(false); cerr != nil && err == nil {
			err = fmt.Errorf("prune: close %s: %w", s.location, cerr)
		}
	}()

	plan, err := prune.NewPlan(ctx, s.inner, s.layout)
	if err != nil {
		return PruneResult{}, fmt.Errorf("prune: %s: nothing changed: %w", s.location, err)
	}

	res = PruneResult{Plan: plan}

	if !yes {
		return res, nil
	}

	// An empty plan is applied too: Apply then removes the empty directories
	// that finished uploads leave below .uploads.
	res.Outcome, err = applyOutcome(s.location, prune.Apply(ctx, s.inner, plan))

	return res, err
}

var errPruneNeedsDir = errors.New(
	"prune needs a store it can list and write: set --dir, store.dir in the " +
		"config file, or " + EnvPrefix + "STORE_DIR, or an s3 store with --s3-bucket",
)

// openPruneStore opens the raw inner driver of the store directory or the
// s3 store cfg locates. The store is neither created nor wrapped read-only,
// because prune lists a store that must exist and removes files from it.
func openPruneStore(
	ctx context.Context,
	cfg StoreConfig,
	stderr io.Writer,
) (_ openedStore, err error) {
	for _, o := range []struct {
		flag string
		set  bool
	}{
		{"--tar", cfg.Tar != ""},
		{"--url", cfg.Url != ""},
		{"--url-write", cfg.UrlWrite},
		{"--stage-dir", cfg.StageDir != ""},
		{"--ssh", cfg.Ssh != ""},
	} {
		if o.set {
			return openedStore{}, fmt.Errorf("%s is set: %w", o.flag, errPruneNeedsDir)
		}
	}

	if cfg.Dir == "" && cfg.S3.Bucket == "" {
		return openedStore{}, errPruneNeedsDir
	}

	layout, err := cfg.validate("")
	if err != nil {
		return openedStore{}, err
	}

	if layout != exportlayout.ModifiedOci && layout != exportlayout.Flat {
		return openedStore{}, fmt.Errorf(
			"store layout %q is not supported: prune handles the layouts %q and %q, "+
				"pass --layout %s or --layout %s",
			layout, exportlayout.ModifiedOci, exportlayout.Flat,
			exportlayout.ModifiedOci, exportlayout.Flat,
		)
	}

	var s openedStore
	if cfg.Dir != "" {
		s, err = openDirStore(ctx, cfg.Dir, false, false, stderr)
	} else {
		s, err = openS3Store(ctx, cfg.S3)
	}

	if err != nil {
		return openedStore{}, err
	}

	s.layout = layout

	// A refused store releases its lock at once.
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close(false))
		}
	}()

	detected, ok, err := exportlayout.Detect(ctx, s.inner)

	switch {
	case err != nil:
		return openedStore{}, fmt.Errorf("%s: %w", s.location, err)
	case !ok || detected == layout:
		return s, nil
	case detected == exportlayout.Registry:
		return openedStore{}, fmt.Errorf(
			"%s holds the layout %q and the configured layout is %q: "+
				"prune does not handle the layout %q",
			s.location, detected, layout, detected,
		)
	default:
		return openedStore{}, s.layoutMismatch(detected)
	}
}

// applyOutcome turns the error of prune.Apply on the store at location into
// the outcome and the error of Prune. A refused plan changed nothing.
func applyOutcome(location string, err error) (PruneOutcome, error) {
	switch {
	case err == nil:
		return PruneRemoved, nil
	case errors.Is(err, prune.ErrRefused):
		return PruneReported, fmt.Errorf("prune: %s: nothing changed: %w", location, err)
	default:
		return PruneIncomplete, fmt.Errorf("prune: %s: removal incomplete: %w", location, err)
	}
}
