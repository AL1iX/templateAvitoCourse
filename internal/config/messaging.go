package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func (c *Config) loadMessaging() error {
	var err error
	c.GRPCAddr, err = requireString("GRPC_ADDR")
	if err != nil {
		return err
	}
	if !validAddress(c.GRPCAddr, true) {
		return fmt.Errorf("GRPC_ADDR must be a listen address with a port")
	}

	c.PushGRPCAddr, err = requireString("PUSH_GRPC_ADDR")
	if err != nil {
		return err
	}
	if !validAddress(c.PushGRPCAddr, false) {
		return fmt.Errorf("PUSH_GRPC_ADDR must be a host and port")
	}

	brokers, err := requireString("BROKER_BROKERS")
	if err != nil {
		return err
	}
	for broker := range strings.SplitSeq(brokers, ",") {
		broker = strings.TrimSpace(broker)
		if !validAddress(broker, false) {
			return fmt.Errorf("BROKER_BROKERS must be a comma-separated list of hosts and ports")
		}
		c.BrokerBrokers = append(c.BrokerBrokers, broker)
	}

	c.BrokerRequestTimeout, err = optionalPositiveDuration("BROKER_REQUEST_TIMEOUT", 3*time.Second)
	if err != nil {
		return err
	}

	for _, spec := range []struct {
		key, fallback string
		destination   *string
	}{
		{"TRIP_EVENTS_TOPIC", "trip.events.v1", &c.TripEventsTopic},
		{"TRIP_COMMANDS_TOPIC", "trip.commands.v1", &c.TripCommandsTopic},
		{"TRIP_COMMANDS_DLQ_TOPIC", "trip.commands.v1.dlq", &c.TripCommandsDLQTopic},
		{"CONSUMER_GROUP", "trip-service", &c.ConsumerGroup},
	} {
		value := os.Getenv(spec.key)
		if value == "" {
			value = spec.fallback
		}
		if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
			return fmt.Errorf("%s must not contain whitespace", spec.key)
		}
		*spec.destination = value
	}
	if c.TripEventsTopic == c.TripCommandsTopic ||
		c.TripEventsTopic == c.TripCommandsDLQTopic ||
		c.TripCommandsTopic == c.TripCommandsDLQTopic {
		return fmt.Errorf("TRIP_EVENTS_TOPIC, TRIP_COMMANDS_TOPIC and TRIP_COMMANDS_DLQ_TOPIC must be distinct")
	}
	return nil
}

func validAddress(address string, listen bool) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || strings.ContainsAny(host, "/?#@") || strings.IndexFunc(host, unicode.IsSpace) >= 0 {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && (listen || (host != "" && n > 0))
}
