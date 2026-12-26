package adminapi

import (
	"hash/maphash"
	"sync"
	"time"
)

const (
	maxFailures   = 5
	failureWindow = time.Minute
)

// attempts slows down those who guess passwords or tokens. Names share a fixed number of
// slots: made up names cannot fill the memory, and two names that share a slot
// only wait for each other.
type attempts struct {
	mutex sync.Mutex
	seed  maphash.Seed
	slots [1024]struct {
		failures int
		until    time.Time
	}
}

func newAttempts() *attempts { return &attempts{seed: maphash.MakeSeed()} }

// start counts an attempt as failed until succeed is called, so that attempts
// made at the same time are all counted. It returns false when there were too many.
func (a *attempts) start(name string, now time.Time) bool {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	slot := &a.slots[a.slot(name)]
	if now.After(slot.until) {
		slot.failures, slot.until = 0, now.Add(failureWindow)
	}
	slot.failures++
	return slot.failures <= maxFailures
}

func (a *attempts) succeed(name string) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	a.slots[a.slot(name)].failures = 0
}

func (a *attempts) slot(name string) uint64 {
	return maphash.String(a.seed, name) % uint64(len(a.slots))
}
