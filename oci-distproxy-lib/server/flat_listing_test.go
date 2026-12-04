package server_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// TestFlatServesWithoutListing runs pushes, pulls, the catalog, the tags list
// and the referrers API on a store whose inner driver refuses every listing
// outside the upload directory.
func TestFlatServesWithoutListing(t *testing.T) {
	dir := t.TempDir()
	inner := &refusingListing{StorageDriver: newDriver(t, dir)}

	baseUrl, stop := startStoppable(t, newExportConfigOn(t, inner, exportlayout.Flat, true))
	g := pushGolden(t, baseUrl)

	stop()

	baseUrl = startServerWith(t, newExportConfigOn(t, inner, exportlayout.Flat, true))
	assertPullBack(t, baseUrl, g)
	assertReferrer(t, baseUrl, g)
	assertJsonList(t, baseUrl+"/v2/_catalog", "repositories", []string{ubuntu})
	assertJsonList(t, baseUrl+"/v2/"+ubuntu+"/tags/list", "tags", []string{"24.04"})

	inner.mu.Lock()
	defer inner.mu.Unlock()

	if len(inner.refused) > 0 {
		t.Errorf("inner listings outside .uploads: %v", inner.refused)
	}

	t.Logf("inner listings under .uploads: %v", inner.allowed)
}

// refusingListing refuses List and Walk outside the upload directory and
// records every listing.
type refusingListing struct {
	storagedriver.StorageDriver

	mu      sync.Mutex
	refused []string
	allowed []string
}

func (d *refusingListing) List(ctx context.Context, p string) ([]string, error) {
	allowed := strings.HasPrefix(p, "/.uploads/")

	d.mu.Lock()
	if allowed {
		d.allowed = append(d.allowed, "List "+p)
	} else {
		d.refused = append(d.refused, "List "+p)
	}
	d.mu.Unlock()

	if allowed {
		return d.StorageDriver.List(ctx, p)
	}

	return nil, fmt.Errorf("list %s refused", p)
}

func (d *refusingListing) Walk(
	_ context.Context,
	p string,
	_ storagedriver.WalkFn,
	_ ...func(*storagedriver.WalkOptions),
) error {
	d.mu.Lock()
	d.refused = append(d.refused, "Walk "+p)
	d.mu.Unlock()

	return fmt.Errorf("walk %s refused", p)
}
