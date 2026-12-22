package positions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

const (
	resultQueued    = "queued"
	resultDuplicate = "duplicate"
	resultDropped   = "dropped"
	resultSuccess   = "success"
	resultError     = "error"
	resultCancelled = "cancelled"
)

type Config struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	Workers        int
	QueueSize      int
	BatchSize      int
	RequestTimeout time.Duration
}

type task struct {
	trip    model.StaleTrip
	version uint64
	scan    trace.SpanContext
}

type Component struct {
	cfg       Config
	finder    staleTripFinder
	gateway   pushGateway
	metrics   positionMetrics
	tracer    trace.Tracer
	logger    *slog.Logger
	newTicker func(time.Duration) ticker

	queueMu   sync.Mutex
	inQueue   *inQueue
	queue     *priorityQueue
	active    atomic.Int64
	abandoned atomic.Int64
	wg        sync.WaitGroup
	forceCtx  context.Context
	abort     context.CancelFunc
	stopScan  context.CancelFunc
}

func New(
	cfg Config,
	finder staleTripFinder,
	gateway pushGateway,
	metrics positionMetrics,
	tracer trace.Tracer,
	logger *slog.Logger,
) *Component {
	return &Component{
		cfg:       cfg,
		finder:    finder,
		gateway:   gateway,
		metrics:   metrics,
		tracer:    tracer,
		logger:    logger,
		newTicker: newTimeTicker,
		inQueue:   newInQueue(),
		queue:     newPriorityQueue(cfg.QueueSize),
	}
}

func (c *Component) Start(ctx context.Context) {
	scanCtx, stopScan := context.WithCancel(ctx)
	c.stopScan = stopScan
	c.forceCtx, c.abort = context.WithCancel(context.WithoutCancel(ctx))

	c.wg.Add(c.cfg.Workers + 1)
	for range c.cfg.Workers {
		go c.worker()
	}
	go c.scan(scanCtx)

	c.logger.InfoContext(ctx, "position polling started",
		"check_interval", c.cfg.CheckInterval, "stale_after", c.cfg.StaleAfter,
		"workers", c.cfg.Workers, "queue_size", c.cfg.QueueSize)
}

func (c *Component) Stop(ctx context.Context) error {
	c.stopScan()
	defer c.abort()

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		c.abort()
		<-done
		c.logger.WarnContext(ctx, "position polling stopped before the queue was drained",
			"abandoned_tasks", c.abandoned.Load())
		return fmt.Errorf("drain position queue: %w", ctx.Err())
	}

	c.logger.InfoContext(ctx, "position polling stopped")
	return nil
}

func (c *Component) Cancel(ctx context.Context, tripID string) {
	c.queueMu.Lock()
	version, cancelled := c.inQueue.cancel(tripID)
	if cancelled {
		c.queue.remove(tripID, version)
	}
	c.queueMu.Unlock()
	if cancelled {
		c.metrics.PositionRequest(ctx, resultCancelled)
		c.logger.DebugContext(ctx, "position request cancelled before processing", "trip_id", tripID)
	}
}

func (c *Component) QueueSize() int {
	return c.queue.size()
}

func (c *Component) ActiveWorkers() int {
	return int(c.active.Load())
}

func (c *Component) scan(ctx context.Context) {
	defer c.wg.Done()
	defer c.queue.shut()

	tk := c.newTicker(c.cfg.CheckInterval)
	defer tk.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C():
			c.tick(ctx)
		}
	}
}

func (c *Component) tick(ctx context.Context) {
	ctx, span := c.tracer.Start(ctx, "positions.scan")
	defer span.End()

	read := 0
	defer func() { c.metrics.StaleScanRows(ctx, read) }()

	var cursor *model.StaleCursor
	for {
		trips, err := c.finder.FindStale(ctx, c.cfg.StaleAfter, c.cfg.BatchSize, cursor)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "find stale trips failed")
			if ctx.Err() == nil {
				c.logger.ErrorContext(ctx, "find stale trips failed", "error", err)
			}
			return
		}
		read += len(trips)

		for _, t := range trips {
			if ctx.Err() != nil {
				return
			}
			if c.enqueue(ctx, t, span.SpanContext()) {
				return
			}
		}
		if len(trips) < c.cfg.BatchSize {
			return
		}

		last := trips[len(trips)-1]
		cursor = &model.StaleCursor{LastActivityAt: last.LastActivityAt, TripID: last.TripID}
	}
}

func (c *Component) enqueue(ctx context.Context, t model.StaleTrip, scan trace.SpanContext) (dropped bool) {
	result, evicted := c.tryEnqueue(t, scan)
	if evicted != nil {
		c.metrics.StaleCheck(ctx, resultDropped)
		c.logger.WarnContext(ctx, "position request queue is full, a trip silent for less time was evicted",
			"trip_id", evicted.trip.TripID, "replaced_by", t.TripID)
	}
	if result == resultDropped {
		c.logger.WarnContext(ctx, "position request queue is full, task dropped", "trip_id", t.TripID)
	}
	c.metrics.StaleCheck(ctx, result)
	return result == resultDropped || evicted != nil
}

func (c *Component) tryEnqueue(t model.StaleTrip, scan trace.SpanContext) (string, *task) {
	c.queueMu.Lock()
	defer c.queueMu.Unlock()

	version, added := c.inQueue.add(t.TripID)
	if !added {
		return resultDuplicate, nil
	}

	accepted, evicted := c.queue.push(task{trip: t, version: version, scan: scan})
	if !accepted {
		c.inQueue.finish(t.TripID, version)
		return resultDropped, nil
	}
	if evicted != nil {
		c.inQueue.finish(evicted.trip.TripID, evicted.version)
	}
	return resultQueued, evicted
}

func (c *Component) worker() {
	defer c.wg.Done()

	for {
		t, ok := c.queue.pop()
		if !ok {
			return
		}
		c.handle(t)
	}
}

func (c *Component) handle(t task) {
	if !c.inQueue.start(t.trip.TripID, t.version) {
		return
	}
	if c.forceCtx.Err() != nil {
		c.inQueue.finish(t.trip.TripID, t.version)
		c.abandoned.Add(1)
		return
	}

	c.active.Add(1)
	defer c.active.Add(-1)

	ctx, span := c.tracer.Start(c.forceCtx, "positions.process",
		trace.WithNewRoot(), trace.WithLinks(trace.Link{SpanContext: t.scan}))
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()

	start := time.Now()
	err := c.requestPosition(ctx, t)
	duration := time.Since(start)
	c.inQueue.finish(t.trip.TripID, t.version)

	result := resultSuccess
	if err != nil {
		result = resultError
		span.RecordError(err)
		span.SetStatus(codes.Error, "position request failed")
		fields := []any{"trip_id", t.trip.TripID, "error", err}
		var failure interface{ GRPCCode() string }
		if errors.As(err, &failure) {
			fields = append(fields, "grpc_code", failure.GRPCCode())
		}
		c.logger.WarnContext(ctx, "position request failed", fields...)
	}
	c.metrics.PositionRequest(ctx, result)
	c.metrics.PositionRequestDuration(ctx, result, duration)
}

func (c *Component) requestPosition(ctx context.Context, t task) error {
	ctx, span := c.tracer.Start(ctx, "push.request_position")
	defer span.End()

	if err := c.gateway.RequestPosition(ctx, t.trip.TripID, t.trip.DriverID); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "push request failed")
		return err
	}
	return nil
}
