package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	keyCheckInterval = "POSITION_CHECK_INTERVAL"
	keyStaleAfter    = "POSITION_STALE_AFTER"
	keyWorkers       = "POSITION_WORKERS"
	keyQueueSize     = "POSITION_QUEUE_SIZE"
	keyBatchSize     = "POSITION_SCAN_BATCH_SIZE"
	keyPushAddr      = "PUSH_GRPC_ADDR"
	keyPushTimeout   = "PUSH_REQUEST_TIMEOUT"
	keyGRPCAddr      = "GRPC_ADDR"
	keyBrokers       = "BROKER_BROKERS"

	testPushAddr = "localhost:9095"
)

var requiredEnv = map[string]string{
	"HTTP_ADDR":                  ":8080",
	keyGRPCAddr:                  ":9091",
	keyBrokers:                   "localhost:19092",
	"LOG_LEVEL":                  "info",
	"SHUTDOWN_TIMEOUT":           "10s",
	"DATABASE_URL":               "postgres://tripgo@localhost:5432/tripgo?sslmode=disable",
	"DATABASE_MAX_CONNS":         "10",
	"DATABASE_MIN_CONNS":         "2",
	"DATABASE_MAX_CONN_LIFETIME": "30m",
	"DATABASE_CONNECT_TIMEOUT":   "5s",
	"DATABASE_QUERY_TIMEOUT":     "3s",
	keyPushAddr:                  testPushAddr,
}

var optionalKeys = []string{
	"IDEMPOTENCY_KEY_TTL",
	"HTTP_READ_TIMEOUT",
	"HTTP_READ_HEADER_TIMEOUT",
	"HTTP_WRITE_TIMEOUT",
	"HTTP_IDLE_TIMEOUT",
	keyCheckInterval,
	keyStaleAfter,
	keyWorkers,
	keyQueueSize,
	keyBatchSize,
	keyPushTimeout,
	"BROKER_REQUEST_TIMEOUT",
	"TRIP_EVENTS_TOPIC",
	"TRIP_COMMANDS_TOPIC",
	"TRIP_COMMANDS_DLQ_TOPIC",
	"CONSUMER_GROUP",
}

func setEnv(t *testing.T, overrides map[string]string) {
	t.Helper()

	for key, value := range requiredEnv {
		t.Setenv(key, value)
	}
	for _, key := range optionalKeys {
		t.Setenv(key, "")
	}
	for key, value := range overrides {
		t.Setenv(key, value)
	}
}

func TestLoadPositionDefaults(t *testing.T) {
	setEnv(t, nil)

	cfg, err := Load()

	require.NoError(t, err)
	require.Equal(t, 30*time.Second, cfg.PositionCheckInterval)
	require.Equal(t, 60*time.Second, cfg.PositionStaleAfter)
	require.Equal(t, 4, cfg.PositionWorkers)
	require.Equal(t, 100, cfg.PositionQueueSize)
	require.Equal(t, 100, cfg.PositionBatchSize)
	require.Equal(t, time.Second, cfg.PushRequestTimeout)
	require.Equal(t, testPushAddr, cfg.PushGRPCAddr)
	require.Equal(t, []string{"localhost:19092"}, cfg.BrokerBrokers)
	require.Equal(t, "trip.commands.v1.dlq", cfg.TripCommandsDLQTopic)
}

func TestLoadPositionOverrides(t *testing.T) {
	setEnv(t, map[string]string{
		keyCheckInterval: "2s",
		keyStaleAfter:    "5s",
		keyWorkers:       "8",
		keyQueueSize:     "10",
		keyBatchSize:     "50",
		keyPushTimeout:   "250ms",
		keyPushAddr:      "push.internal:8443",
		keyBrokers:       "broker1:9092, [::1]:9092",
	})

	cfg, err := Load()

	require.NoError(t, err)
	require.Equal(t, 2*time.Second, cfg.PositionCheckInterval)
	require.Equal(t, 5*time.Second, cfg.PositionStaleAfter)
	require.Equal(t, 8, cfg.PositionWorkers)
	require.Equal(t, 10, cfg.PositionQueueSize)
	require.Equal(t, 50, cfg.PositionBatchSize)
	require.Equal(t, 250*time.Millisecond, cfg.PushRequestTimeout)
	require.Equal(t, "push.internal:8443", cfg.PushGRPCAddr)
	require.Equal(t, []string{"broker1:9092", "[::1]:9092"}, cfg.BrokerBrokers)
}

func TestLoadRejectsInvalidPositionSettings(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "check interval is zero", key: keyCheckInterval, value: "0s"},
		{name: "check interval is negative", key: keyCheckInterval, value: "-5s"},
		{name: "check interval is not a duration", key: keyCheckInterval, value: "often"},
		{name: "check interval has a carriage return", key: keyCheckInterval, value: "30s\r"},
		{name: "stale after is zero", key: keyStaleAfter, value: "0s"},
		{name: "stale after has no unit", key: keyStaleAfter, value: "60"},
		{name: "workers is zero", key: keyWorkers, value: "0"},
		{name: "workers is negative", key: keyWorkers, value: "-1"},
		{name: "workers is not a number", key: keyWorkers, value: "four"},
		{name: "queue size is zero", key: keyQueueSize, value: "0"},
		{name: "queue size is not a number", key: keyQueueSize, value: "1.5"},
		{name: "batch size is zero", key: keyBatchSize, value: "0"},
		{name: "batch size is negative", key: keyBatchSize, value: "-100"},
		{name: "batch size is not a number", key: keyBatchSize, value: "many"},
		{name: "push timeout is zero", key: keyPushTimeout, value: "0s"},
		{name: "push timeout has no unit", key: keyPushTimeout, value: "1"},
		{name: "push address is missing", key: keyPushAddr, value: ""},
		{name: "push address is a URL", key: keyPushAddr, value: "http://localhost:8090"},
		{name: "push address has no host", key: keyPushAddr, value: ":9090"},
		{name: "push address has no port", key: keyPushAddr, value: "localhost"},
		{name: "push address has a user", key: keyPushAddr, value: "user@localhost:8090"},
		{name: "broker address is missing", key: keyBrokers, value: ""},
		{name: "broker list has empty entry", key: keyBrokers, value: "broker:9092,"},
		{name: "broker timeout is negative", key: "BROKER_REQUEST_TIMEOUT", value: "-1s"},
		{name: "gRPC address is missing", key: keyGRPCAddr, value: ""},
		{name: "gRPC port is invalid", key: keyGRPCAddr, value: ":70000"},
		{name: "DLQ matches commands topic", key: "TRIP_COMMANDS_DLQ_TOPIC", value: "trip.commands.v1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, map[string]string{tc.key: tc.value})

			_, err := Load()

			require.ErrorContains(t, err, tc.key)
		})
	}
}
