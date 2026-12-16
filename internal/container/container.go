package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"

	"github.com/AL1iX/templateAvitoCourse/internal/config"
	"github.com/AL1iX/templateAvitoCourse/internal/consumer/tripcommands"
	"github.com/AL1iX/templateAvitoCourse/internal/gateway/push"
	"github.com/AL1iX/templateAvitoCourse/internal/gateway/tripevents"
	tripgrpc "github.com/AL1iX/templateAvitoCourse/internal/grpc"
	"github.com/AL1iX/templateAvitoCourse/internal/http/domainerror"
	"github.com/AL1iX/templateAvitoCourse/internal/http/health"
	"github.com/AL1iX/templateAvitoCourse/internal/http/middleware"
	listposhttp "github.com/AL1iX/templateAvitoCourse/internal/http/position/list"
	saveposhttp "github.com/AL1iX/templateAvitoCourse/internal/http/position/save"
	"github.com/AL1iX/templateAvitoCourse/internal/http/router"
	createhttp "github.com/AL1iX/templateAvitoCourse/internal/http/trip/create"
	finishhttp "github.com/AL1iX/templateAvitoCourse/internal/http/trip/finish"
	gethttp "github.com/AL1iX/templateAvitoCourse/internal/http/trip/get"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/postgres"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/postgres/transaction"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/telemetry"
	triprepo "github.com/AL1iX/templateAvitoCourse/internal/repository/trip"
	listposuc "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/list"
	saveposuc "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/save"
	positionwatch "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/watch"
	createuc "github.com/AL1iX/templateAvitoCourse/internal/usecase/trip/create"
	finishuc "github.com/AL1iX/templateAvitoCourse/internal/usecase/trip/finish"
	getuc "github.com/AL1iX/templateAvitoCourse/internal/usecase/trip/get"
	"github.com/AL1iX/templateAvitoCourse/internal/worker/positions"
)

const (
	instrumentationName        = "github.com/AL1iX/templateAvitoCourse"
	idempotencyCleanupInterval = time.Hour
)

type Container struct {
	server          *http.Server
	grpcServer      *tripgrpc.Server
	grpcAddr        string
	pool            *pgxpool.Pool
	tripRepo        *triprepo.Repository
	pushClient      *push.Client
	poller          *positions.Component
	positionHub     *positionwatch.Hub
	broker          *kafka.Client
	commands        *tripcommands.Consumer
	telemetry       *telemetry.Telemetry
	logger          *slog.Logger
	shutdownTimeout time.Duration

	shutdownDeadline time.Time
}

func New(ctx context.Context, cfg config.Config) (*Container, error) {
	tel, err := telemetry.New(ctx, cfg.LogLevel)
	if err != nil {
		return nil, fmt.Errorf("init telemetry: %w", err)
	}

	c, err := build(ctx, cfg, tel)
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		_ = tel.Shutdown(shutdownCtx)
		return nil, err
	}
	return c, nil
}

func build(ctx context.Context, cfg config.Config, tel *telemetry.Telemetry) (_ *Container, err error) {
	logger := tel.Logger

	m, err := newMetrics(tel)
	if err != nil {
		return nil, err
	}

	pool, err := postgres.NewPool(ctx, cfg, m.queryTracer)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	defer func() {
		if err != nil {
			pool.Close()
		}
	}()

	txManager := transaction.New(pool, cfg.DatabaseQueryTimeout)
	tripRepo := triprepo.New(txManager, cfg.IdempotencyKeyTTL)

	meter := tel.MeterProvider.Meter(instrumentationName)
	err = telemetry.RegisterActiveTrips(meter, tripRepo.CountActive)
	if err != nil {
		return nil, err
	}

	pushClient, err := push.New(cfg.PushGRPCAddr, cfg.PushRequestTimeout, tel.Propagator, meter, logger)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			pushClient.Close()
		}
	}()

	broker, err := kafka.New(ctx, cfg.BrokerBrokers, cfg.ConsumerGroup, cfg.TripCommandsTopic,
		cfg.BrokerRequestTimeout, meter, tel.TracerProvider.Tracer(instrumentationName), tel.Propagator, logger)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.BrokerRequestTimeout)
			defer cancel()
			broker.Close(closeCtx)
		}
	}()

	poller := positions.New(
		positions.Config{
			CheckInterval:  cfg.PositionCheckInterval,
			StaleAfter:     cfg.PositionStaleAfter,
			Workers:        cfg.PositionWorkers,
			QueueSize:      cfg.PositionQueueSize,
			BatchSize:      cfg.PositionBatchSize,
			RequestTimeout: cfg.PushRequestTimeout,
		},
		tripRepo, pushClient, m.positions, tel.TracerProvider.Tracer(instrumentationName), logger,
	)
	err = telemetry.RegisterPositionQueue(meter, poller.QueueSize, poller.ActiveWorkers)
	if err != nil {
		return nil, err
	}

	createUC := createuc.New(tripRepo, tripRepo, txManager, m.trips, logger)
	commands, err := tripcommands.New(createuc.NewCommandHandler(tripRepo, tripRepo, txManager, m.trips, logger),
		broker, cfg.TripCommandsDLQTopic, 2*cfg.BrokerRequestTimeout, meter, logger)
	if err != nil {
		return nil, err
	}
	getUC := getuc.New(tripRepo)
	positionHub := positionwatch.New(positionwatch.BufferSize)
	finishUC, err := tripevents.New(positionwatch.NewFinish(finishuc.New(tripRepo, txManager, m.trips, logger), positionHub),
		broker, cfg.TripEventsTopic, meter, logger)
	if err != nil {
		return nil, err
	}
	savePositionUC := positionwatch.NewSave(saveposuc.New(tripRepo, txManager, m.trips), positionHub)
	listPositionsUC := listposuc.New(tripRepo, tripRepo)

	grpcServer, err := tripgrpc.New(createUC, getUC, finishUC, savePositionUC, listPositionsUC,
		poller, positionHub, cfg.ShutdownTimeout, logger, tel.TracerProvider, tel.Propagator, meter)
	if err != nil {
		return nil, err
	}

	errMapper := domainerror.New(logger)
	handler := router.New(
		createhttp.New(createUC, errMapper),
		gethttp.New(getUC, errMapper),
		finishhttp.New(finishUC, errMapper),
		saveposhttp.New(savePositionUC, poller, errMapper),
		listposhttp.New(listPositionsUC, errMapper),
		health.New(pool, cfg.DatabaseConnectTimeout, logger),
		errMapper,
		middleware.Recover(errMapper),
		middleware.Tracing(tel.TracerProvider, tel.Propagator),
		middleware.Logging(logger),
		m.httpMiddle,
	)

	return &Container{
		server: &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           handler,
			ReadTimeout:       cfg.HTTPReadTimeout,
			ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
			WriteTimeout:      cfg.HTTPWriteTimeout,
			IdleTimeout:       cfg.HTTPIdleTimeout,
		},
		grpcServer:      grpcServer,
		grpcAddr:        cfg.GRPCAddr,
		pool:            pool,
		tripRepo:        tripRepo,
		pushClient:      pushClient,
		poller:          poller,
		positionHub:     positionHub,
		broker:          broker,
		commands:        commands,
		telemetry:       tel,
		logger:          logger,
		shutdownTimeout: cfg.ShutdownTimeout,
	}, nil
}

func (c *Container) Run(ctx context.Context) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", c.grpcAddr)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("listen gRPC: %w", err)
	}
	defer listener.Close()

	cleanupCtx, stopCleanup := context.WithCancel(context.WithoutCancel(ctx))
	var cleanup sync.WaitGroup
	cleanup.Add(1)
	go func() {
		defer cleanup.Done()
		c.cleanupExpiredKeys(cleanupCtx)
	}()
	pollCtx, stopPoll := context.WithCancel(context.WithoutCancel(ctx))
	defer stopPoll()
	c.poller.Start(pollCtx)

	errCh := make(chan error, 3)
	consumerCtx, stopConsumer := context.WithCancel(context.WithoutCancel(ctx))
	defer stopConsumer()
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		if err := c.broker.Run(consumerCtx, c.commands.Handle); err != nil {
			errCh <- fmt.Errorf("consume trip commands: %w", err)
		}
	}()

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		c.logger.Info("http server starting", "addr", c.server.Addr)
		if err := c.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http server: %w", err)
		}
	}()

	grpcDone := make(chan struct{})
	go func() {
		defer close(grpcDone)
		c.logger.Info("grpc server starting", "addr", listener.Addr().String())
		if err := c.grpcServer.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			errCh <- fmt.Errorf("grpc server: %w", err)
		}
	}()

	var serveErr error
	select {
	case err := <-errCh:
		serveErr = err
	case <-ctx.Done():
		c.logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.shutdownTimeout)
	defer cancel()
	c.shutdownDeadline, _ = shutdownCtx.Deadline()

	return errors.Join(serveErr, c.shutdown(shutdownCtx, serveDone, grpcDone, consumerDone,
		stopConsumer, stopPoll, stopCleanup, &cleanup))
}

func (c *Container) shutdown(
	ctx context.Context, serveDone, grpcDone, consumerDone <-chan struct{},
	stopConsumer, stopPoll, stopCleanup context.CancelFunc, cleanup *sync.WaitGroup,
) error {
	var errs []error

	c.positionHub.Close()
	c.grpcServer.ShutdownHealth()
	grpcShutdown := make(chan error, 1)
	go func() { grpcShutdown <- c.shutdownGRPC(ctx) }()
	if err := c.server.Shutdown(ctx); err != nil {
		c.logger.WarnContext(ctx, "http server did not stop in time, closing connections", "error", err)
		_ = c.server.Close()
		errs = append(errs, fmt.Errorf("graceful shutdown: %w", err))
	} else {
		c.logger.InfoContext(ctx, "http server stopped")
	}
	<-serveDone
	if err := <-grpcShutdown; err != nil {
		errs = append(errs, err)
	}
	<-grpcDone

	stopConsumer()
	select {
	case <-consumerDone:
	case <-ctx.Done():
		c.broker.Close(ctx)
		<-consumerDone
		errs = append(errs, fmt.Errorf("stop trip command consumer: %w", ctx.Err()))
	}

	stopPoll()
	if err := c.poller.Stop(ctx); err != nil {
		errs = append(errs, err)
	}

	stopCleanup()
	cleanup.Wait()

	return errors.Join(errs...)
}

func (c *Container) shutdownGRPC(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.grpcServer.GracefulStop()
	}()
	select {
	case <-done:
		c.logger.InfoContext(ctx, "grpc server stopped")
		return nil
	case <-ctx.Done():
		c.logger.WarnContext(ctx, "grpc server did not stop in time, closing connections", "error", ctx.Err())
		c.grpcServer.Stop()
		return fmt.Errorf("graceful grpc shutdown: %w", ctx.Err())
	}
}

// cleanupExpiredKeys deletes expired idempotency keys at start and then every
// idempotencyCleanupInterval until ctx is cancelled. Correctness does not
// depend on it: expired keys are already ignored on read.
func (c *Container) cleanupExpiredKeys(ctx context.Context) {
	ticker := time.NewTicker(idempotencyCleanupInterval)
	defer ticker.Stop()

	c.logger.InfoContext(ctx, "idempotency cleanup started", "interval", idempotencyCleanupInterval)
	defer c.logger.InfoContext(ctx, "idempotency cleanup stopped")

	for {
		n, err := c.tripRepo.DeleteExpiredKeys(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			c.logger.Error("idempotency cleanup failed", "error", err)
		case n > 0:
			c.logger.Info("expired idempotency keys deleted", "count", n)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Container) Close(ctx context.Context) {
	deadline := c.shutdownDeadline
	if deadline.IsZero() {
		deadline = time.Now().Add(c.shutdownTimeout)
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	c.pushClient.Close()
	c.broker.Close(ctx)
	if err := c.telemetry.Shutdown(ctx); err != nil {
		c.logger.Warn("telemetry shutdown failed", "error", err)
	}
	c.pool.Close()
}
