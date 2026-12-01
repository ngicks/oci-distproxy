package writeonce

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	"golang.org/x/sync/errgroup"
)

const lockTestRepo = "docker.io/library/ubuntu"

func TestHandlerSerializesOneTag(t *testing.T) {
	tags := &storingTags{}
	next := newGateNext(tags, "v1")
	h := NewHandler(next, tags)

	bodyA, bodyB := `{"schemaVersion":2,"a":1}`, `{"schemaVersion":2,"b":1}`

	var group errgroup.Group

	var recA, recB *httptest.ResponseRecorder

	group.Go(func() error {
		recA = serveLockTest(t, h, "v1", bodyA)
		return nil
	})

	<-next.entered

	group.Go(func() error {
		recB = serveLockTest(t, h, "v1", bodyB)
		return nil
	})

	// B must wait for A before it checks the tag. A short wait cannot prove
	// the absence of a lookup, but a missing lock shows up here in most runs.
	time.Sleep(50 * time.Millisecond)

	if n := tags.lookups(); n != 1 {
		t.Errorf("%d tag lookups while A is in next, want 1", n)
	}

	close(next.release)

	_ = group.Wait()

	if recA.Code != http.StatusCreated {
		t.Errorf("A: status %d, want 201", recA.Code)
	}

	if recB.Code != http.StatusConflict ||
		!strings.Contains(recB.Body.String(), "tag v1 points at "+
			digest.FromString(bodyA).String()) {
		t.Errorf("B: status %d, body %s, want 409 naming the digest of A", recB.Code, recB.Body)
	}

	if n := next.calls(); n != 1 {
		t.Errorf("next called %d times, want 1", n)
	}
}

func TestHandlerDoesNotBlockOtherTags(t *testing.T) {
	tags := &storingTags{}
	next := newGateNext(tags, "v1")
	h := NewHandler(next, tags).(*handler)

	other := tagOnOtherStripe(t, h.locks, "v1")

	var group errgroup.Group

	group.Go(func() error {
		serveLockTest(t, h, "v1", `{"schemaVersion":2}`)
		return nil
	})

	<-next.entered

	done := make(chan int, 1)

	go func() { done <- serveLockTest(t, h, other, `{"schemaVersion":2}`).Code }()

	select {
	case code := <-done:
		if code != http.StatusCreated {
			t.Errorf("PUT %s while v1 is held: status %d, want 201", other, code)
		}
	case <-time.After(10 * time.Second):
		t.Errorf("PUT %s still waits while v1 is held", other)
	}

	close(next.release)

	_ = group.Wait()
}

func TestHandlerUnlocksOnPanic(t *testing.T) {
	tags := &storingTags{}
	h := NewHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("next failed")
	}), tags)

	func() {
		defer func() { _ = recover() }()

		serveLockTest(t, h, "v1", `{"schemaVersion":2}`)
	}()

	done := make(chan struct{})

	go func() {
		defer close(done)
		defer func() { _ = recover() }()

		serveLockTest(t, h, "v1", `{"schemaVersion":2}`)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("second PUT of v1 still waits after next panicked")
	}
}

// tagOnOtherStripe returns a tag whose key falls on another stripe than the
// key of tag, so the test does not depend on the random seed.
func tagOnOtherStripe(t *testing.T, locks *stripedLocks, tag string) string {
	t.Helper()

	held := locks.stripe(lockTestRepo + ":" + tag)

	for i := range 1000 {
		other := fmt.Sprintf("other%d", i)
		if locks.stripe(lockTestRepo+":"+other) != held {
			return other
		}
	}

	t.Fatal("no tag on another stripe")

	return ""
}

func serveLockTest(t *testing.T, h http.Handler, tag, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		"/v2/"+lockTestRepo+"/manifests/"+tag,
		strings.NewReader(body),
	)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// gateNext stands in for the registry. It stores the tag the way the
// registry does. A PUT of gated signals entered and waits for release.
type gateNext struct {
	tags     *storingTags
	gated    string
	entered  chan struct{}
	release  chan struct{}
	mu       sync.Mutex
	numCalls int
}

func newGateNext(tags *storingTags, gated string) *gateNext {
	return &gateNext{
		tags:    tags,
		gated:   gated,
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
}

func (n *gateNext) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	n.numCalls++
	n.mu.Unlock()

	b, _ := io.ReadAll(r.Body)
	tag := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]

	if tag == n.gated {
		n.entered <- struct{}{}

		<-n.release
	}

	n.tags.store(tag, digest.FromBytes(b))
	w.WriteHeader(http.StatusCreated)
}

func (n *gateNext) calls() int {
	n.mu.Lock()
	defer n.mu.Unlock()

	return n.numCalls
}

// storingTags resolves the tags gateNext stored.
type storingTags struct {
	mu         sync.Mutex
	tags       map[string]digest.Digest
	numLookups int
}

func (s *storingTags) ResolveTag(_ context.Context, _, tag string) (digest.Digest, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.numLookups++
	dgst, ok := s.tags[tag]

	return dgst, ok, nil
}

func (s *storingTags) store(tag string, dgst digest.Digest) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.tags == nil {
		s.tags = map[string]digest.Digest{}
	}

	s.tags[tag] = dgst
}

func (s *storingTags) lookups() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.numLookups
}
