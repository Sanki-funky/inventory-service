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
	}
	if cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestReadsValuesFromEnvironment(t *testing.T) {
	cfg, err := FromLookup(env(map[string]string{
		"PORT":             "9090",
		"LOG_LEVEL":        "DEBUG",
		"SHUTDOWN_TIMEOUT": "30s",
		"DATABASE_URL":     "postgresql://app:pw@inventory-db:5432/inventory_db",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Config{
		Port:            9090,
		LogLevel:        slog.LevelDebug,
		ShutdownTimeout: 30 * time.Second,
		DatabaseURL:     "postgresql://app:pw@inventory-db:5432/inventory_db",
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
	}))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"PORT", "LOG_LEVEL", "SHUTDOWN_TIMEOUT", "DATABASE_URL"} {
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
