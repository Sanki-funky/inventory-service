// Package config reads the service configuration from environment variables.
//
// Every setting has a default that works for local development, so the service
// starts with no environment at all. A value that is set but invalid stops the
// service at startup instead of being silently replaced by the default.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"
)

// DefaultPort is this service's port when PORT is unset. Each service has its
// own, so they can all run side by side on one machine.
const DefaultPort = 8083

// DefaultDatabaseURL points at the local Postgres container from the README.
const DefaultDatabaseURL = "postgres://inventory:inventory@localhost:5435/inventory_db?sslmode=disable"

// DefaultNATSURL points at a local NATS server with JetStream, as in the README.
const DefaultNATSURL = "nats://localhost:4222"

// DefaultCatalogURL is catalog-service running locally with go run. In
// Kubernetes it's the catalog Service, such as http://catalog:8080.
const DefaultCatalogURL = "http://localhost:8080"

// Config holds every setting the service reads at startup.
type Config struct {
	// Port is the HTTP port for the API, health checks and metrics. PORT, default DefaultPort.
	Port int
	// LogLevel is the minimum level written to the log. LOG_LEVEL, default info.
	LogLevel slog.Level
	// ShutdownTimeout is how long in-flight requests get to finish after
	// SIGTERM. SHUTDOWN_TIMEOUT, default 10s.
	ShutdownTimeout time.Duration
	// DatabaseURL is the PostgreSQL connection URL. It holds the password, so
	// it's never logged. DATABASE_URL, default DefaultDatabaseURL.
	DatabaseURL string
	// NATSURL is the NATS server with JetStream that inventory reads
	// sales.completed events from. It may hold credentials, so it's never
	// logged. NATS_URL, default DefaultNATSURL.
	NATSURL string
	// CatalogURL is catalog-service's base URL, which inventory asks for the
	// recipe of each product sold. CATALOG_URL, default DefaultCatalogURL.
	CatalogURL string
	// CatalogGRPCAddr is catalog-service's gRPC address, such as
	// catalog:9080. When set, inventory asks for recipes over gRPC instead of
	// REST (CatalogURL). CATALOG_GRPC_ADDR, default empty: REST.
	CatalogGRPCAddr string
	// CatalogTimeout is how long one recipe lookup waits for catalog before
	// giving up; the sale is then retried later. CATALOG_TIMEOUT, default 2s.
	CatalogTimeout time.Duration
}

// Load reads the configuration from the process environment.
func Load() (Config, error) {
	return FromLookup(os.LookupEnv)
}

// FromLookup reads the configuration through lookup, which behaves like
// os.LookupEnv. Tests pass a map-backed function instead of touching the
// real environment. All invalid values are reported together.
func FromLookup(lookup func(string) (string, bool)) (Config, error) {
	r := reader{lookup: lookup}
	cfg := Config{
		Port:            read(&r, "PORT", DefaultPort, parsePort),
		LogLevel:        read(&r, "LOG_LEVEL", slog.LevelInfo, parseLevel),
		ShutdownTimeout: read(&r, "SHUTDOWN_TIMEOUT", 10*time.Second, parsePositiveDuration),
		DatabaseURL:     readSecret(&r, "DATABASE_URL", DefaultDatabaseURL, parseDatabaseURL),
		NATSURL:         readSecret(&r, "NATS_URL", DefaultNATSURL, parseNATSURL),
		CatalogURL:      read(&r, "CATALOG_URL", DefaultCatalogURL, parseCatalogURL),
		CatalogGRPCAddr: read(&r, "CATALOG_GRPC_ADDR", "", parseHostPort),
		CatalogTimeout:  read(&r, "CATALOG_TIMEOUT", 2*time.Second, parsePositiveDuration),
	}
	return cfg, errors.Join(r.errs...)
}

type reader struct {
	lookup func(string) (string, bool)
	errs   []error
}

// read returns the parsed value of key, or fallback when key is unset or empty.
func read[T any](r *reader, key string, fallback T, parse func(string) (T, error)) T {
	return readValue(r, key, fallback, parse, true)
}

// readSecret is read for values that contain a password: its error names the
// variable but doesn't repeat the value.
func readSecret[T any](r *reader, key string, fallback T, parse func(string) (T, error)) T {
	return readValue(r, key, fallback, parse, false)
}

func readValue[T any](r *reader, key string, fallback T, parse func(string) (T, error), showValue bool) T {
	raw, ok := r.lookup(key)
	if !ok || raw == "" {
		return fallback
	}
	value, err := parse(raw)
	if err != nil {
		if showValue {
			err = fmt.Errorf("%s=%q: %w", key, raw, err)
		} else {
			err = fmt.Errorf("%s: %w", key, err)
		}
		r.errs = append(r.errs, err)
		return fallback
	}
	return value
}

func parsePort(raw string) (int, error) {
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("must be a number from 1 to 65535")
	}
	return port, nil
}

func parseLevel(raw string) (slog.Level, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(raw)); err != nil {
		return level, errors.New("must be debug, info, warn or error")
	}
	return level, nil
}

func parsePositiveDuration(raw string) (time.Duration, error) {
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return 0, errors.New("must be a positive duration such as 10s or 1m")
	}
	return duration, nil
}

// parseDatabaseURL accepts postgres:// and postgresql:// URLs with a host.
// The error never includes the URL, because it contains the password.
func parseDatabaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		return "", errors.New("must be a URL such as postgres://user:password@host:5432/database")
	}
	return raw, nil
}

// parseNATSURL accepts nats://, tls://, ws:// and wss:// URLs with a host.
// The error never includes the URL, because it may contain credentials.
func parseNATSURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("must be a URL such as nats://host:4222")
	}
	switch u.Scheme {
	case "nats", "tls", "ws", "wss":
		return raw, nil
	}
	return "", errors.New("must be a URL such as nats://host:4222")
}

// parseHostPort accepts a host and a port, such as catalog:9080.
func parseHostPort(raw string) (string, error) {
	host, port, err := net.SplitHostPort(raw)
	if err != nil || host == "" {
		return "", errors.New("must be a host and port such as catalog:9080")
	}
	if _, err := parsePort(port); err != nil {
		return "", errors.New("must be a host and port such as catalog:9080")
	}
	return raw, nil
}

// parseCatalogURL accepts http:// and https:// URLs with a host, such as
// http://catalog:8080.
func parseCatalogURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("must be a URL such as http://catalog:8080")
	}
	return raw, nil
}
