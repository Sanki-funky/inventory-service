// Package postgres is the PostgreSQL adapter: the connection pool, the
// migrations, and the repositories that implement the use cases' interfaces.
package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Open creates a connection pool for databaseURL. It doesn't connect yet:
// connections are opened when first needed. So the service starts even while
// the database is down, and its readiness check (pool.Ping) reports the
// outage instead of the process crashing.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		// pgx's message can repeat the URL, which holds the password.
		return nil, errors.New("invalid database URL")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	return pool, nil
}
