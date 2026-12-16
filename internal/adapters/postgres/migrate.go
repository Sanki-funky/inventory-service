package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// waitForDatabase is how long Migrate waits for the database to accept
// connections. In Kubernetes the migrate initContainer often starts before
// the database pod is ready, for example on the first install.
const (
	waitForDatabase = time.Minute
	retryInterval   = 2 * time.Second
)

// Migrate applies the migrations in fsys that the database doesn't have yet,
// in version order. Applied versions are recorded in the goose_db_version
// table. While it runs, it holds a Postgres advisory lock, so pods that start
// at the same time take turns instead of migrating twice.
func Migrate(ctx context.Context, databaseURL string, fsys fs.FS, logger *slog.Logger) error {
	connConfig, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return errors.New("invalid database URL")
	}
	db := stdlib.OpenDB(*connConfig)
	defer db.Close()

	if err := waitUntilReachable(ctx, db, logger); err != nil {
		return err
	}

	// Another pod holding the lock: check again every second, for up to 5 minutes.
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, fsys,
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true), // only the SQL files in fsys
		goose.WithSlog(logger),
	)
	if errors.Is(err, goose.ErrNoMigrations) {
		logger.Info("no migrations to apply")
		return nil
	}
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}

	results, err := provider.Up(ctx)
	for _, result := range results {
		logger.Info("migration applied",
			slog.String("file", result.Source.Path),
			slog.Duration("duration", result.Duration))
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	logger.Info("database schema is up to date",
		slog.Int("applied", len(results)), slog.Int64("version", version))
	return nil
}

// waitUntilReachable pings the database until it answers, for up to waitForDatabase.
func waitUntilReachable(ctx context.Context, db *sql.DB, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, waitForDatabase)
	defer cancel()
	for {
		err := db.PingContext(ctx)
		if err == nil {
			return nil
		}
		logger.Warn("database not reachable yet, retrying", slog.Any("error", err))
		select {
		case <-ctx.Done():
			return fmt.Errorf("database not reachable: %w", err)
		case <-time.After(retryInterval):
		}
	}
}
