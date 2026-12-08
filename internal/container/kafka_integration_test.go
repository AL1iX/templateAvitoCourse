//go:build integration

package container_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/AL1iX/templateAvitoCourse/internal/config"
	"github.com/AL1iX/templateAvitoCourse/internal/container"
)

const (
	kafkaTestTimeout = 10 * time.Second
	ephemeralAddr    = "127.0.0.1:0"
)

func TestKafkaCommandsCreateTripsAndSendBadRecordsToDLQ(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", unreachableCollector)
	cfg, err := config.Load()
	require.NoError(t, err, "run make test-integration to load the lab environment")
	cfg.HTTPAddr = ephemeralAddr
	cfg.GRPCAddr = ephemeralAddr
	cfg.PositionCheckInterval = time.Hour
	prefix := "tripgo-it-" + uuid.NewString()
	cfg.TripCommandsTopic = prefix + "-commands"
	cfg.TripCommandsDLQTopic = prefix + "-dlq"
	cfg.ConsumerGroup = prefix + "-group"

	broker, admin := kafkaTestBroker(t, cfg)
	firstDriver, secondDriver := uuid.NewString(), uuid.NewString()
	db := kafkaTestDB(t, cfg.DatabaseURL, firstDriver, secondDriver)
	runKafkaTestApp(t, cfg)

	firstID, secondID := uuid.NewString(), uuid.NewString()
	duplicate := tripCommandJSON(firstID, firstDriver)
	publishTripCommand(t, broker, cfg.TripCommandsTopic, firstDriver, duplicate)
	publishTripCommand(t, broker, cfg.TripCommandsTopic, firstDriver, duplicate)
	bad := publishTripCommand(t, broker, cfg.TripCommandsTopic, firstDriver, []byte("{bad json"))
	last := publishTripCommand(t, broker, cfg.TripCommandsTopic, secondDriver, tripCommandJSON(secondID, secondDriver))
	waitForKafkaTestCommit(t, admin, cfg.ConsumerGroup, last)

	ctx, cancel := context.WithTimeout(t.Context(), kafkaTestTimeout)
	defer cancel()
	groups, err := admin.Lag(ctx, cfg.ConsumerGroup)
	require.NoError(t, err)
	group, exists := groups[cfg.ConsumerGroup]
	require.True(t, exists)
	require.NoError(t, group.Error())
	partition, exists := group.Lag[last.Topic][last.Partition]
	require.True(t, exists)
	require.NoError(t, partition.Err)
	require.Zero(t, partition.Lag)

	var trips int
	err = db.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id IN ($1, $2)", firstDriver, secondDriver).Scan(&trips)
	require.NoError(t, err)
	require.Equal(t, 2, trips)

	var processed int
	err = db.QueryRow(ctx, `SELECT count(*) FROM processed_commands AS c JOIN trips AS t ON c.trip_id = t.id
		WHERE (c.command_id = $1 AND t.driver_id = $2) OR (c.command_id = $3 AND t.driver_id = $4)`,
		firstID, firstDriver, secondID, secondDriver).Scan(&processed)
	require.NoError(t, err)
	require.Equal(t, 2, processed)

	assertKafkaTestDLQ(t, ctx, admin, cfg, bad)
}

func kafkaTestBroker(t *testing.T, cfg config.Config) (*kgo.Client, *kadm.Client) {
	t.Helper()
	broker, err := kgo.NewClient(kgo.SeedBrokers(cfg.BrokerBrokers...), kgo.RecordDeliveryTimeout(kafkaTestTimeout))
	require.NoError(t, err)
	t.Cleanup(broker.Close)

	admin := kadm.NewClient(broker)
	topics := []string{cfg.TripCommandsTopic, cfg.TripCommandsDLQTopic}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), kafkaTestTimeout)
		defer cancel()
		_, err := admin.DeleteGroup(ctx, cfg.ConsumerGroup)
		if err != nil {
			assert.ErrorIs(t, err, kerr.GroupIDNotFound)
		}
		deleted, err := admin.DeleteTopics(ctx, topics...)
		assert.NoError(t, err)
		for _, result := range deleted {
			if result.Err != nil {
				assert.ErrorIs(t, result.Err, kerr.UnknownTopicOrPartition)
			}
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), kafkaTestTimeout)
	defer cancel()
	created, err := admin.CreateTopics(ctx, 1, 1, nil, topics...)
	require.NoError(t, err)
	require.NoError(t, created.Error())
	return broker, admin
}

func kafkaTestDB(t *testing.T, databaseURL, firstDriver, secondDriver string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), kafkaTestTimeout)
	defer cancel()
	db, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), kafkaTestTimeout)
		defer cancel()
		_, err := db.Exec(ctx, "DELETE FROM trips WHERE driver_id IN ($1, $2)", firstDriver, secondDriver)
		assert.NoError(t, err)
	})
	return db
}

func runKafkaTestApp(t *testing.T, cfg config.Config) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	app, err := container.New(ctx, cfg)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			assert.NoError(t, err)
			app.Close(context.WithoutCancel(t.Context()))
		case <-time.After(shutdownBound):
			t.Error("app did not shut down after the Kafka test")
		}
	})
}

func tripCommandJSON(commandID, driverID string) []byte {
	return fmt.Appendf(nil, `{"command_id":%q,"user_id":%q,"driver_id":%q,"start_point":{"latitude":0,"longitude":0},"end_point":{"latitude":56.8,"longitude":60.6},"price":0,"issued_at":%q}`,
		commandID, uuid.NewString(), driverID, time.Now().UTC().Format(time.RFC3339))
}

func publishTripCommand(t *testing.T, broker *kgo.Client, topic, key string, value []byte) *kgo.Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), kafkaTestTimeout)
	defer cancel()
	record, err := broker.ProduceSync(ctx, &kgo.Record{Topic: topic, Key: []byte(key), Value: value}).First()
	require.NoError(t, err)
	return record
}

func waitForKafkaTestCommit(t *testing.T, admin *kadm.Client, group string, last *kgo.Record) {
	t.Helper()
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		offsets, err := admin.FetchOffsets(ctx, group)
		if !assert.NoError(collect, err) {
			return
		}
		committed, ok := offsets.Lookup(last.Topic, last.Partition)
		if assert.True(collect, ok, "commands partition has no committed offset yet") {
			assert.NoError(collect, committed.Err)
			assert.Equal(collect, last.Offset+1, committed.At)
		}
	}, 25*time.Second, 100*time.Millisecond)
}

func assertKafkaTestDLQ(t *testing.T, ctx context.Context, admin *kadm.Client, cfg config.Config, bad *kgo.Record) {
	t.Helper()
	const partition = 0
	endOffsets, err := admin.ListEndOffsets(ctx, cfg.TripCommandsDLQTopic)
	require.NoError(t, err)
	end, ok := endOffsets.Lookup(cfg.TripCommandsDLQTopic, partition)
	require.True(t, ok)
	require.NoError(t, end.Err)
	require.EqualValues(t, 1, end.Offset, "only the malformed command goes to DLQ")

	reader, err := kgo.NewClient(kgo.SeedBrokers(cfg.BrokerBrokers...), kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{
		cfg.TripCommandsDLQTopic: {partition: kgo.NewOffset().AtStart()},
	}))
	require.NoError(t, err)
	defer reader.Close()
	fetched := reader.PollRecords(ctx, 1)
	require.Empty(t, fetched.Errors())
	require.Len(t, fetched.Records(), 1)
	dead := fetched.Records()[0]
	require.Equal(t, bad.Key, dead.Key)
	require.Equal(t, bad.Value, dead.Value)

	headers := make(map[string]string, len(dead.Headers))
	for _, header := range dead.Headers {
		headers[header.Key] = string(header.Value)
	}
	require.NotEmpty(t, headers["dlq.reason"])
	require.NotEmpty(t, headers["dlq.error"])
	require.Equal(t, bad.Topic, headers["dlq.original_topic"])
	require.Equal(t, strconv.FormatInt(int64(bad.Partition), 10), headers["dlq.original_partition"])
	require.Equal(t, strconv.FormatInt(bad.Offset, 10), headers["dlq.original_offset"])
	_, err = time.Parse(time.RFC3339Nano, headers["dlq.occurred_at"])
	require.NoError(t, err)
}
