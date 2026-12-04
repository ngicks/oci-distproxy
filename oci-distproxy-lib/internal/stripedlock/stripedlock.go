// Package stripedlock serializes work per key with a fixed set of mutexes.
package stripedlock

import (
	"hash/maphash"
	"sync"
)

const stripes = 64

// Locks serializes the work on one key. A fixed set of stripes bounds the
// memory without tracking which keys are in use, at the cost of serializing
// unrelated keys that share a stripe.
//
// A holder that takes at most one stripe of a set at a time cannot deadlock
// on that set.
//
// No golang.org/x/sync primitive covers a lock per key. singleflight would
// hand the first caller's result to a concurrent caller with different
// content, which must fail instead. A semaphore per stripe would only add a
// context-aware acquire, and every holder bounds its own hold time.
type Locks struct {
	seed    maphash.Seed
	stripes [stripes]sync.Mutex
}

// New seeds each set on its own, so keys that collide in one set rarely
// collide in another.
func New() *Locks {
	return &Locks{seed: maphash.MakeSeed()}
}

// Lock locks the stripe of key and returns its unlock.
func (l *Locks) Lock(key string) (unlock func()) {
	m := &l.stripes[l.Stripe(key)]
	m.Lock()

	return m.Unlock
}

// Stripe returns the index of the stripe of key.
func (l *Locks) Stripe(key string) uint64 {
	return maphash.String(l.seed, key) % stripes
}
