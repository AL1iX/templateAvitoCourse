package positions

import "sync"

type queueEntry struct {
	version uint64
	running bool
}

type inQueue struct {
	mu      sync.Mutex
	next    uint64
	entries map[string]queueEntry
}

func newInQueue() *inQueue {
	return &inQueue{entries: make(map[string]queueEntry)}
}

func (q *inQueue) add(tripID string) (uint64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if _, exists := q.entries[tripID]; exists {
		return 0, false
	}
	q.next++
	q.entries[tripID] = queueEntry{version: q.next}
	return q.next, true
}

func (q *inQueue) cancel(tripID string) (uint64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	entry, exists := q.entries[tripID]
	if !exists || entry.running {
		return 0, false
	}
	delete(q.entries, tripID)
	return entry.version, true
}

func (q *inQueue) start(tripID string, version uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	entry, exists := q.entries[tripID]
	if !exists || entry.version != version || entry.running {
		return false
	}
	entry.running = true
	q.entries[tripID] = entry
	return true
}

func (q *inQueue) finish(tripID string, version uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	entry, exists := q.entries[tripID]
	if !exists || entry.version != version {
		return false
	}
	delete(q.entries, tripID)
	return true
}
