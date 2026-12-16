package usecase

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
)

// SaleRepository applies sales to the stock. The PostgreSQL adapter
// implements it.
type SaleRepository interface {
	// IsProcessed reports whether the event was already applied.
	IsProcessed(ctx context.Context, eventID uuid.UUID) (bool, error)
	// ApplySale lowers the stock of each used ingredient, records a sale
	// movement for each, and marks the event as processed, all in one
	// transaction. If the event was already processed it changes nothing
	// and returns false.
	ApplySale(ctx context.Context, deduction domain.SaleDeduction) (applied bool, err error)
}

// Sales deducts the ingredients of sold products from the stock.
type Sales struct {
	repo    SaleRepository
	catalog Catalog
}

func NewSales(repo SaleRepository, catalog Catalog) *Sales {
	return &Sales{repo: repo, catalog: catalog}
}

// ApplyResult says what Apply did with an event.
type ApplyResult string

const (
	// Applied means the stock was lowered.
	Applied ApplyResult = "applied"
	// Duplicate means the event was applied before; nothing changed.
	Duplicate ApplyResult = "duplicate"
)

// Apply deducts the ingredients of one sales.completed event. Events can
// arrive more than once; each is applied only once.
//
// The errors tell the caller whether trying again can help:
//   - a *domain.ValidationError or ErrRecipeNotFound: never, the event is
//     broken or refers to a recipe catalog doesn't have.
//   - ErrCatalogUnavailable, or any other error (such as the database being
//     down): probably, later.
func (s *Sales) Apply(ctx context.Context, sale domain.SaleCompleted) (ApplyResult, error) {
	if err := sale.Validate(); err != nil {
		return "", err
	}
	// Checked first, so a redelivered event is acknowledged without asking
	// catalog, even while catalog is down. ApplySale checks again inside its
	// transaction, which is what makes it safe.
	done, err := s.repo.IsProcessed(ctx, sale.EventID)
	if err != nil {
		return "", err
	}
	if done {
		return Duplicate, nil
	}

	// The event says which tenant it belongs to. Catalog is asked as that
	// tenant, the same way an HTTP request carries its tenant.
	ctx = tenant.WithID(ctx, sale.TenantID)
	recipes := make(map[domain.RecipeKey]domain.Recipe, len(sale.Lines))
	for _, line := range sale.Lines {
		key := domain.RecipeKey{ProductID: line.ProductID, Version: line.RecipeVersion}
		if _, ok := recipes[key]; ok {
			continue
		}
		recipe, err := s.catalog.Recipe(ctx, line.ProductID, line.RecipeVersion)
		if err != nil {
			return "", fmt.Errorf("recipe of product %s version %d: %w", line.ProductID, line.RecipeVersion, err)
		}
		recipes[key] = recipe
	}

	deduction, err := domain.NewSaleDeduction(sale, recipes)
	if err != nil {
		return "", err
	}
	applied, err := s.repo.ApplySale(ctx, deduction)
	if err != nil {
		return "", err
	}
	if !applied {
		return Duplicate, nil
	}
	return Applied, nil
}
