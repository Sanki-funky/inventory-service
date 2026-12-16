// Package usecase holds inventory's operations. Each one reads the tenant
// from the context, applies the domain rules and calls the interfaces it
// defines here. The adapters implement those interfaces.
package usecase

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
)

// StockRepository stores stock levels and their movements. Every method
// works inside one tenant. The PostgreSQL adapter implements it.
type StockRepository interface {
	// RecordCount sets the stock of each counted ingredient to the counted
	// quantity and records the difference as a count movement, all in one
	// transaction. It returns one line per counted ingredient, in the
	// count's order.
	RecordCount(ctx context.Context, count domain.Count) ([]domain.CountedLine, error)
	// List returns the stock of every ingredient the location has a level
	// for, sorted by ingredient id.
	List(ctx context.Context, tenantID, locationID uuid.UUID) ([]domain.StockLevel, error)
}

// Stock is the operations on stock levels: counting and listing.
type Stock struct {
	repo StockRepository
	now  func() time.Time
}

func NewStock(repo StockRepository) *Stock {
	return &Stock{repo: repo, now: time.Now}
}

// CountInput is the input for Count.
type CountInput struct {
	LocationID uuid.UUID
	Lines      []domain.CountLine
}

// CountResult is what a count changed.
type CountResult struct {
	LocationID uuid.UUID
	CountedAt  time.Time
	Lines      []domain.CountedLine
}

// Count records a stock count at a location of the current tenant. The first
// count of an ingredient is its opening stock.
func (s *Stock) Count(ctx context.Context, input CountInput) (CountResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return CountResult{}, err
	}
	// Postgres stores microseconds, so drop the rest: the returned time then
	// equals the stored one.
	countedAt := s.now().UTC().Truncate(time.Microsecond)

	count, err := domain.NewCount(tenantID, input.LocationID, input.Lines, countedAt)
	if err != nil {
		return CountResult{}, err
	}
	lines, err := s.repo.RecordCount(ctx, count)
	if err != nil {
		return CountResult{}, err
	}
	return CountResult{LocationID: count.LocationID, CountedAt: countedAt, Lines: lines}, nil
}

// List returns the current stock at a location of the current tenant.
func (s *Stock) List(ctx context.Context, locationID uuid.UUID) ([]domain.StockLevel, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if locationID == uuid.Nil {
		return nil, &domain.ValidationError{Field: "locationId", Message: "is required"}
	}
	return s.repo.List(ctx, tenantID, locationID)
}
