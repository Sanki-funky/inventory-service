package postgres

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

// StockRepository implements usecase.StockRepository. Every query filters by
// tenant_id.
type StockRepository struct {
	pool *pgxpool.Pool
}

func NewStockRepository(pool *pgxpool.Pool) *StockRepository {
	return &StockRepository{pool: pool}
}

// RecordCount sets each counted ingredient's stock_levels row to the counted
// quantity and adds a count movement with the difference, in one transaction.
func (r *StockRepository) RecordCount(ctx context.Context, count domain.Count) ([]domain.CountedLine, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin count: %w", err)
	}
	// Does nothing once the transaction is committed.
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the rows in ingredient id order. Sales will do the same, so two
	// transactions never wait for each other in opposite orders (a deadlock).
	ordered := slices.Clone(count.Lines)
	slices.SortFunc(ordered, func(a, b domain.CountLine) int {
		return bytes.Compare(a.IngredientID[:], b.IngredientID[:])
	})

	differences := make(map[uuid.UUID]int64, len(ordered))
	for _, line := range ordered {
		// One statement sets the new quantity and returns the old one
		// (RETURNING old.*, PostgreSQL 18+). It holds the row lock, so a sale
		// for the same ingredient can't slip in between reading the old
		// quantity and writing the new one. old.quantity is NULL when the
		// ingredient had no stock level yet: its first count.
		var previous *int64
		err := tx.QueryRow(ctx,
			`INSERT INTO stock_levels (tenant_id, location_id, ingredient_id, quantity, updated_at)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (tenant_id, location_id, ingredient_id)
			 DO UPDATE SET quantity = EXCLUDED.quantity, updated_at = EXCLUDED.updated_at
			 RETURNING old.quantity`,
			count.TenantID, count.LocationID, line.IngredientID, line.Quantity, count.CountedAt,
		).Scan(&previous)
		if err != nil {
			return nil, fmt.Errorf("set stock level: %w", err)
		}

		difference := line.Quantity
		if previous != nil {
			difference -= *previous
		}
		differences[line.IngredientID] = difference

		_, err = tx.Exec(ctx,
			`INSERT INTO stock_movements (tenant_id, location_id, ingredient_id, kind, quantity_delta, occurred_at)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			count.TenantID, count.LocationID, line.IngredientID, string(domain.KindCount), difference, count.CountedAt)
		if err != nil {
			return nil, fmt.Errorf("insert count movement: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit count: %w", err)
	}

	// The result follows the order of the request, not the lock order.
	counted := make([]domain.CountedLine, 0, len(count.Lines))
	for _, line := range count.Lines {
		counted = append(counted, domain.CountedLine{
			IngredientID: line.IngredientID,
			Quantity:     line.Quantity,
			Difference:   differences[line.IngredientID],
		})
	}
	return counted, nil
}

func (r *StockRepository) List(ctx context.Context, tenantID, locationID uuid.UUID) ([]domain.StockLevel, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT ingredient_id, quantity, updated_at
		 FROM stock_levels
		 WHERE tenant_id = $1 AND location_id = $2
		 ORDER BY ingredient_id`,
		tenantID, locationID)
	if err != nil {
		return nil, fmt.Errorf("list stock: %w", err)
	}
	levels, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.StockLevel, error) {
		var level domain.StockLevel
		err := row.Scan(&level.IngredientID, &level.Quantity, &level.UpdatedAt)
		level.UpdatedAt = level.UpdatedAt.UTC()
		return level, err
	})
	if err != nil {
		return nil, fmt.Errorf("list stock: %w", err)
	}
	return levels, nil
}
