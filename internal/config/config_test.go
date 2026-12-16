package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func TestDefaultsWhenNothingIsSet(t *testing.T) {
	cfg, err := FromLookup(env(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Config{
		Port:            DefaultPort,
		LogLevel:        slog.LevelInfo,
		ShutdownTimeout: 10 * time.Second,
		DatabaseURL:     DefaultDatabaseURL,
		NATSURL:         DefaultNATSURL,
		CatalogURL:      DefaultCatalogURL,
		CatalogTimeout:  2 * time.Second,
	}
	if cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestReadsValuesFromEnvironment(t *testing.T) {
	cfg, err := FromLookup(env(map[string]string{
		"PORT":              "9090",
		"LOG_LEVEL":         "DEBUG",
		"SHUTDOWN_TIMEOUT":  "30s",
		"DATABASE_URL":      "postgresql://app:pw@inventory-db:5432/inventory_db",
		"NATS_URL":          "nats://nats:4222",
		"CATALOG_URL":       "http://catalog:8080",
		"CATALOG_GRPC_ADDR": "catalog:9080",
		"CATALOG_TIMEOUT":   "5s",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Config{
		Port:            9090,
		LogLevel:        slog.LevelDebug,
		ShutdownTimeout: 30 * time.Second,
		DatabaseURL:     "postgresql://app:pw@inventory-db:5432/inventory_db",
		NATSURL:         "nats://nats:4222",
		CatalogURL:      "http://catalog:8080",
		CatalogGRPCAddr: "catalog:9080",
		CatalogTimeout:  5 * time.Second,
	}
	if cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestEmptyValueMeansDefault(t *testing.T) {
	cfg, err := FromLookup(env(map[string]string{"PORT": ""}))
	if err != nil || cfg.Port != DefaultPort {
		t.Errorf("port = %d, err = %v; want %d and no error", cfg.Port, err, DefaultPort)
	}
}

func TestReportsEveryInvalidValue(t *testing.T) {
	_, err := FromLookup(env(map[string]string{
		"PORT":             "80a",
		"LOG_LEVEL":        "loud",
		"SHUTDOWN_TIMEOUT": "-5s",
		"DATABASE_URL":     "mysql://localhost/db",
		"NATS_URL":         "http://localhost:4222",
		"CATALOG_URL":      "ftp://catalog",
		"CATALOG_TIMEOUT":  "0s",
	}))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"PORT", "LOG_LEVEL", "SHUTDOWN_TIMEOUT", "DATABASE_URL", "NATS_URL", "CATALOG_URL", "CATALOG_TIMEOUT"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not mention %s", err, key)
		}
	}
}

func TestRejectsOutOfRangePort(t *testing.T) {
	for _, port := range []string{"0", "65536", "-1"} {
		if _, err := FromLookup(env(map[string]string{"PORT": port})); err == nil {
			t.Errorf("PORT=%s: expected an error", port)
		}
	}
}

func TestInvalidDatabaseURLErrorHidesThePassword(t *testing.T) {
	for _, raw := range []string{
		"postgres://app:s3cret@host:notaport/db", // url.Parse fails and its error repeats the URL
		"http://app:s3cret@host/db",              // wrong scheme
		"postgres://app:s3cret@/db",              // no host
	} {
		_, err := FromLookup(env(map[string]string{"DATABASE_URL": raw}))
		if err == nil {
			t.Errorf("%s: expected an error", raw)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("error %q contains the password", err)
		}
	}
}

func TestCatalogURLNeedsHTTPAndAHost(t *testing.T) {
	for _, raw := range []string{"catalog:8080", "ftp://catalog", "http://", "grpc://catalog:9090"} {
		if _, err := FromLookup(env(map[string]string{"CATALOG_URL": raw})); err == nil {
			t.Errorf("CATALOG_URL=%s: expected an error", raw)
		}
	}
	for _, raw := range []string{"http://catalog:8080", "https://catalog.example.com/"} {
		cfg, err := FromLookup(env(map[string]string{"CATALOG_URL": raw}))
		if err != nil || cfg.CatalogURL != raw {
			t.Errorf("CATALOG_URL=%s: got %q, %v", raw, cfg.CatalogURL, err)
		}
	}
}

func TestInvalidNATSURLErrorHidesTheCredentials(t *testing.T) {
	for _, raw := range []string{"http://user:s3cret@nats:4222", "nats://user:s3cret@", "user:s3cret@nats:4222"} {
		_, err := FromLookup(env(map[string]string{"NATS_URL": raw}))
		if err == nil {
			t.Errorf("%s: expected an error", raw)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("error %q contains the password", err)
		}
	}
}

func TestCatalogGRPCAddrNeedsAHostAndAPort(t *testing.T) {
	for _, raw := range []string{"catalog", ":9080", "catalog:port", "catalog:70000", "http://catalog:9080"} {
		if _, err := FromLookup(env(map[string]string{"CATALOG_GRPC_ADDR": raw})); err == nil {
			t.Errorf("CATALOG_GRPC_ADDR=%s: expected an error", raw)
		}
	}
	for _, raw := range []string{"catalog:9080", "localhost:9080", "[::1]:9080"} {
		cfg, err := FromLookup(env(map[string]string{"CATALOG_GRPC_ADDR": raw}))
		if err != nil || cfg.CatalogGRPCAddr != raw {
			t.Errorf("CATALOG_GRPC_ADDR=%s: got %q, %v", raw, cfg.CatalogGRPCAddr, err)
		}
	}
}
