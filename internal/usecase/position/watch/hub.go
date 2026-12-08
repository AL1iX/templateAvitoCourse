package watch

import (
	"errors"
	"sync"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

const BufferSize = 32

var (
	ErrClosed       = errors.New("position subscriptions are closed")
	ErrSlowConsumer = errors.New("position subscriber is too slow")
)

type Hub struct {
	mu          sync.Mutex
	subscribers map[string]map[*Subscription]struct{}
	operations  map[string]*operation
	bufferSize  int
	closed      bool
}

type Subscription struct {
	hub       *Hub
	tripID    string
	updates   chan *trip.Position
	finishing chan struct{}
	done      chan struct{}
	err       error
}

func New(bufferSize int) *Hub {
	return &Hub{
		subscribers: make(map[string]map[*Subscription]struct{}),
		operations:  make(map[string]*operation),
		bufferSize:  bufferSize,
	}
}

func (h *Hub) Subscribe(tripID string) (*Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return nil, ErrClosed
	}
	sub := &Subscription{
		hub: h, tripID: tripID, updates: make(chan *trip.Position, h.bufferSize),
		finishing: make(chan struct{}), done: make(chan struct{}),
	}
	group := h.subscribers[tripID]
	if group == nil {
		group = make(map[*Subscription]struct{})
		h.subscribers[tripID] = group
	}
	group[sub] = struct{}{}
	return sub, nil
}

func (h *Hub) Publish(position *trip.Position) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for sub := range h.subscribers[position.TripID()] {
		select {
		case <-sub.finishing:
			continue
		default:
		}
		select {
		case sub.updates <- position:
		default:
			h.remove(sub, ErrSlowConsumer)
		}
	}
}

func (h *Hub) Finish(tripID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for sub := range h.subscribers[tripID] {
		select {
		case <-sub.finishing:
		default:
			close(sub.updates)
			close(sub.finishing)
		}
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.closed = true
	for _, group := range h.subscribers {
		for sub := range group {
			h.remove(sub, nil)
		}
	}
}

func (h *Hub) remove(sub *Subscription, err error) {
	group := h.subscribers[sub.tripID]
	if _, exists := group[sub]; !exists {
		return
	}
	delete(group, sub)
	if len(group) == 0 {
		delete(h.subscribers, sub.tripID)
	}
	sub.err = err
	close(sub.done)
}

func (s *Subscription) Updates() <-chan *trip.Position { return s.updates }

func (s *Subscription) Finishing() <-chan struct{} { return s.finishing }

func (s *Subscription) Done() <-chan struct{} { return s.done }

func (s *Subscription) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.remove(s, nil)
}
