package writeonce

import "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/stripedlock"

// stripedLocks serializes the work on one key.
//
// A request takes the stripe of the handler before any stripe of the driver
// and never in the other order. The handler and the driver each own a
// separate set and hold one stripe at a time, so the two sets cannot
// deadlock.
type stripedLocks = stripedlock.Locks

func newStripedLocks() *stripedLocks {
	return stripedlock.New()
}
