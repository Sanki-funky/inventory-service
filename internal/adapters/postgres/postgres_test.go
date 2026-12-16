package postgres

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Sanki-funky/inventory-service/migrations"
)

// Nothing listens on port 1, so connections fail right away.
const unreachableURL = "postgres://inventory:s3cret@127.0.0.1:1/inventory_db?sslmode=disable&connect_timeout=1"

func TestOpenSucceedsWhileTheDatabaseIsDown(t *testing.T) {
	pool, err := Open(context.Background(), unreachableURL)
	if err != nil {
		t.Fatalf("Open must not connect, got %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(context.Background()); err == nil {
		t.Fatal("Ping succeeded, but nothing listens on that port")
	}
}

func TestOpenRejectsAnInvalidURLWithoutShowingIt(t *testing.T) {
	_, err := Open(context.Background(), "postgres://inventory:s3cret@host:notaport/db")
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error %q contains the password", err)
	}
}

func TestOpenAndPing(t *testing.T) {
	pool, err := Open(context.Background(), newTestDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestMigrateGivesUpWhenTheDatabaseStaysDown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := Migrate(ctx, unreachableURL, fstest.MapFS{}, discardLogger())
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error %q contains the password", err)
	}
}

func TestMigrateWithNoMigrationsDoesNothing(t *testing.T) {
	if err := Migrate(context.Background(), newTestDatabase(t), fstest.MapFS{}, discardLogger()); err != nil {
		t.Fatal(err)
	}
}

// Two small migrations, so the test doesn't depend on inventory's real schema.
var exampleMigrations = fstest.MapFS{
	"00001_create_things.sql": {Data: []byte(`
-- +goose Up
CREATE TABLE things (id INT PRIMARY KEY);
-- +goose Down
DROP TABLE things;
`)},
	"00002_add_thing_name.sql": {Data: []byte(`
-- +goose Up
ALTER TABLE things ADD COLUMN name TEXT NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE things DROP COLUMN name;
`)},
	"README.md": {Data: []byte("not a migration, ignored")},
}

func TestMigrateAppliesEachMigrationOnce(t *testing.T) {
	databaseURL := newTestDatabase(t)
	ctx := context.Background()

	// The second run must find nothing to do: ADD COLUMN would fail if
	// 00002 ran again.
	for run := 1; run <= 2; run++ {
		if err := Migrate(ctx, databaseURL, exampleMigrations, discardLogger()); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}

	pool, err := Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, "INSERT INTO things (id, name) VALUES (1, 'x')"); err != nil {
		t.Fatalf("schema is not migrated: %v", err)
	}
}

// Pods that start together run migrate at the same time. The advisory lock
// makes them take turns, so every run succeeds.
func TestConcurrentMigrationsTakeTurns(t *testing.T) {
	databaseURL := newTestDatabase(t)
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Go(func() {
			errs <- Migrate(context.Background(), databaseURL, exampleMigrations, discardLogger())
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

// The real migrations in migrations/ must apply to an empty database.
func TestInventoryMigrationsApply(t *testing.T) {
	if err := Migrate(context.Background(), newTestDatabase(t), migrations.FS, discardLogger()); err != nil {
		t.Fatal(err)
	}
}
