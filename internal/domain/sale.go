package domain

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// SaleCompletedSubject is the NATS subject sales-service publishes a
// SaleCompleted event on.
const SaleCompletedSubject = "sales.completed"

// MaxSaleQuantity is the most of one product a sale line may have. Sales
// never sends more; the limit keeps a broken event from deducting absurd
// amounts.
const MaxSaleQuantity = 10_000

// SaleCompleted is a sale recorded at the till, as sales-service announces
// it. Its JSON form is sales-service's contract
// api/events/sales.completed.v1.schema.json; the events adapter reads it.
type SaleCompleted struct {
	// EventID is the same on every redelivery, so inventory can deduct each
	// sale only once.
	EventID    uuid.UUID
	OccurredAt time.Time
	TenantID   uuid.UUID
	LocationID uuid.UUID
	SaleID     uuid.UUID
	Lines      []SaleLine
}

// SaleLine is one product of a sale.
type SaleLine struct {
	ProductID uuid.UUID
	Quantity  int
	// RecipeVersion is the catalog recipe that applied when the product was
	// sold. Inventory deducts exactly this version.
	RecipeVersion int
}

// Validate checks the rules inventory relies on. An event that breaks them
// can never be applied, however often it's delivered.
func (e SaleCompleted) Validate() error {
	switch {
	case e.EventID == uuid.Nil:
		return &ValidationError{Field: "eventId", Message: "is required"}
	case e.TenantID == uuid.Nil:
		return &ValidationError{Field: "tenantId", Message: "is required"}
	case e.LocationID == uuid.Nil:
		return &ValidationError{Field: "locationId", Message: "is required"}
	case e.OccurredAt.IsZero():
		return &ValidationError{Field: "occurredAt", Message: "is required"}
	case len(e.Lines) == 0:
		return &ValidationError{Field: "lines", Message: "must have at least one line"}
	}
	for i, line := range e.Lines {
		field := fmt.Sprintf("lines[%d]", i)
		switch {
		case line.ProductID == uuid.Nil:
			return &ValidationError{Field: field + ".productId", Message: "is required"}
		case line.Quantity < 1 || line.Quantity > MaxSaleQuantity:
			return &ValidationError{Field: field + ".quantity", Message: fmt.Sprintf("must be from 1 to %d", MaxSaleQuantity)}
		case line.RecipeVersion < 1:
			return &ValidationError{Field: field + ".recipeVersion", Message: "must be 1 or more"}
		}
	}
	return nil
}

// SaleDeduction is what one sale takes out of the stock at its location:
// for each ingredient, how much the sold products used.
type SaleDeduction struct {
	EventID    uuid.UUID
	TenantID   uuid.UUID
	LocationID uuid.UUID
	OccurredAt time.Time
	// Used is a positive amount per ingredient, in its unit.
	Used map[uuid.UUID]int64
}

// NewSaleDeduction adds up the ingredients of every line of the sale.
// recipes must hold the recipe of each line's product and version.
func NewSaleDeduction(sale SaleCompleted, recipes map[RecipeKey]Recipe) (SaleDeduction, error) {
	used := make(map[uuid.UUID]int64)
	for i, line := range sale.Lines {
		recipe, ok := recipes[RecipeKey{ProductID: line.ProductID, Version: line.RecipeVersion}]
		if !ok {
			return SaleDeduction{}, fmt.Errorf("no recipe for line %d: product %s version %d", i, line.ProductID, line.RecipeVersion)
		}
		for ingredientID, amount := range recipe.Usage(line.Quantity) {
			used[ingredientID] += amount
		}
	}
	return SaleDeduction{
		EventID:    sale.EventID,
		TenantID:   sale.TenantID,
		LocationID: sale.LocationID,
		OccurredAt: sale.OccurredAt,
		Used:       used,
	}, nil
}

// RecipeKey names one version of one product's recipe.
type RecipeKey struct {
	ProductID uuid.UUID
	Version   int
}
