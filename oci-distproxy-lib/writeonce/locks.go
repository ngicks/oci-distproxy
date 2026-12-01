package writeonce

import (
	"hash/maphash"
	"sync"
)

const lockStripes = 64

// stripedLocks serializes the work on one key. A fixed set of stripes bounds
// the memory without tracking which keys are in use, at the cost of
// serializing unrelated keys that share a stripe.
//
// A holder takes at most one stripe of a set at a time, so the stripes of one
// set cannot deadlock. The handler and the driver each own a separate set. A
// request takes the stripe of the handler before any stripe of the driver
// and never in the other order, so the two sets cannot deadlock either.
//
// No golang.org/x/sync primitive covers a lock per key. singleflight would
// hand the first caller's result to a concurrent caller with different
// content, which must fail instead. A semaphore per stripe would only add a
// context-aware acquire, and every holder bounds its own hold time.
type stripedLocks struct {
	seed    maphash.Seed
	stripes [lockStripes]sync.Mutex
}

// newStripedLocks seeds each set on its own, so keys that collide in one set
// rarely collide in another.
func newStripedLocks() *stripedLocks {
	return &stripedLocks{seed: maphash.MakeSeed()}
}

func (l *stripedLocks) lock(key string) (unlock func()) {
	m := &l.stripes[l.stripe(key)]
	m.Lock()

	return m.Unlock
}

func (l *stripedLocks) stripe(key string) uint64 {
	return maphash.String(l.seed, key) % lockStripes
}
