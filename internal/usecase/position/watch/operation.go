package watch

import "context"

type operation struct {
	busy  chan struct{}
	users int
}

func (h *Hub) lockOperation(ctx context.Context, tripID string) (func(), error) {
	h.mu.Lock()
	op := h.operations[tripID]
	if op == nil {
		op = &operation{busy: make(chan struct{}, 1)}
		h.operations[tripID] = op
	}
	op.users++
	h.mu.Unlock()

	select {
	case op.busy <- struct{}{}:
		return func() {
			<-op.busy
			h.releaseOperation(tripID, op)
		}, nil
	case <-ctx.Done():
		h.releaseOperation(tripID, op)
		return nil, ctx.Err()
	}
}

func (h *Hub) releaseOperation(tripID string, op *operation) {
	h.mu.Lock()
	defer h.mu.Unlock()
	op.users--
	if op.users == 0 {
		delete(h.operations, tripID)
	}
}
