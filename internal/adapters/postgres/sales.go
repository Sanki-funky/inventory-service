package postgres

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

// SaleRepository implements usecase.SaleRepository.
type SaleRepository struct {
	pool *pgxpool.Pool
}

func NewSaleRepository(pool *pgxpool.Pool) *SaleRepository {
	return &SaleRepository{pool: pool}
}

func (r *SaleRepository) IsProcessed(ctx context.Context, eventID uuid.UUID) (bool, error) {
	var processed bool
	err := r.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM processed_events WHERE event_id = $1)`, eventID).Scan(&processed)
	if err != nil {
		return false, fmt.Errorf("check processed event: %w", err)
	}
	return processed, nil
}

// ApplySale marks the event as processed, then lowers each ingredient's
// stock level and records a sale movement for it, in one transaction. So
// either the whole sale is deducted and remembered, or nothing is.
func (r *SaleRepository) ApplySale(ctx context.Context, deduction domain.SaleDeduction) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin sale: %w", err)
	}
	// Does nothing once the transaction is committed.
	defer func() { _ = tx.Rollback(ctx) }()

	// The primary key decides whether the event is new. If another delivery
	// of the same event is being applied at the same moment, this INSERT
	// waits for it, then finds the row and does nothing.
	tag, err := tx.Exec(ctx,
		`INSERT INTO processed_events (event_id, tenant_id) VALUES ($1, $2)
		 ON CONFLICT (event_id) DO NOTHING`,
		deduction.EventID, deduction.TenantID)
	if err != nil {
		return false, fmt.Errorf("mark event processed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil // already applied
	}

	// Lock the rows in ingredient id order, the same order as counts, so a
	// count and a sale never wait for each other in opposite orders.
	ingredients := slices.SortedFunc(maps.Keys(deduction.Used), func(a, b uuid.UUID) int {
		return bytes.Compare(a[:], b[:])
	})
	for _, ingredientID := range ingredients {
		delta := -deduction.Used[ingredientID]

		// An ingredient that was never counted starts at 0 and goes negative:
		// the sale happened, so it's recorded either way.
		_, err := tx.Exec(ctx,
			`INSERT INTO stock_levels (tenant_id, location_id, ingredient_id, quantity, updated_at)
			 VALUES ($1, $2, $3, $4, now())
			 ON CONFLICT (tenant_id, location_id, ingredient_id)
			 DO UPDATE SET quantity = stock_levels.quantity + EXCLUDED.quantity, updated_at = EXCLUDED.updated_at`,
			deduction.TenantID, deduction.LocationID, ingredientID, delta)
		if err != nil {
			return false, fmt.Errorf("lower stock level: %w", err)
		}

		_, err = tx.Exec(ctx,
			`INSERT INTO stock_movements
			     (tenant_id, location_id, ingredient_id, kind, quantity_delta, source_event_id, occurred_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			deduction.TenantID, deduction.LocationID, ingredientID, string(domain.KindSale), delta,
			deduction.EventID, deduction.OccurredAt)
		if err != nil {
			return false, fmt.Errorf("insert sale movement: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit sale: %w", err)
	}
	return true, nil
}
