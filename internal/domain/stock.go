// Package domain holds inventory's entities and business rules. It knows
// nothing about HTTP, SQL or NATS.
package domain

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Quantities are whole numbers in the ingredient's unit (g, ml or pcs), the
// same as in catalog's recipes, so inventory's arithmetic is exact. Inventory
// doesn't need to know the unit: 2 × 18 g is 36 whatever the unit is called.

// MovementKind is why the stock of an ingredient changed.
type MovementKind string

const (
	// KindCount is a stock count: someone counted the ingredient and the
	// stock was set to what they found. Its delta is the difference.
	KindCount MovementKind = "count"
	// KindSale is ingredients used by a sale, from a sales.completed event.
	KindSale MovementKind = "sale"
)

// Movement is one change to the stock of one ingredient at one location.
// Movements are never changed or deleted: together they are the stock's
// history, and the current stock is their sum.
type Movement struct {
	ID           uuid.UUID
	TenantID     uuid.UUID
	LocationID   uuid.UUID
	IngredientID uuid.UUID
	Kind         MovementKind
	// Delta is how much the stock changed: negative for a sale.
	Delta int64
	// SourceEventID is the event that caused the movement, such as the
	// sales.completed event of a sale. uuid.Nil for a count.
	SourceEventID uuid.UUID
	// OccurredAt is when it happened in the bar, such as the time of the sale.
	OccurredAt time.Time
}

// StockLevel is how much of one ingredient a location has now.
type StockLevel struct {
	IngredientID uuid.UUID
	Quantity     int64
	UpdatedAt    time.Time
}

// Limits on a count, so one request can't overload the service.
const (
	MaxCountLines = 500
	// MaxQuantity is the largest quantity of one ingredient: 1 000 000 000 g
	// is a thousand tonnes, far more than any bar keeps.
	MaxQuantity = 1_000_000_000
)

// CountLine is what was found of one ingredient.
type CountLine struct {
	IngredientID uuid.UUID
	Quantity     int64
}

// Count is a stock count at one location: for each listed ingredient, how
// much is actually there. Ingredients that aren't listed keep their stock.
type Count struct {
	TenantID   uuid.UUID
	LocationID uuid.UUID
	Lines      []CountLine
	CountedAt  time.Time
}

// CountedLine is the result of a count for one ingredient.
type CountedLine struct {
	IngredientID uuid.UUID
	// Quantity is the stock now, which is what was counted.
	Quantity int64
	// Difference is the counted quantity minus the stock inventory expected:
	// negative means something went missing, such as spilled milk.
	Difference int64
}

// NewCount checks the input and builds a count.
//
// It doesn't check that the ingredients exist in catalog: inventory only
// stores their ids. That check needs the catalog client (a later step).
func NewCount(tenantID, locationID uuid.UUID, lines []CountLine, countedAt time.Time) (Count, error) {
	if locationID == uuid.Nil {
		return Count{}, &ValidationError{Field: "locationId", Message: "is required"}
	}
	switch {
	case len(lines) == 0:
		return Count{}, &ValidationError{Field: "lines", Message: "must have at least one line"}
	case len(lines) > MaxCountLines:
		return Count{}, &ValidationError{Field: "lines", Message: fmt.Sprintf("must have at most %d lines", MaxCountLines)}
	}
	seen := make(map[uuid.UUID]bool, len(lines))
	for i, line := range lines {
		field := fmt.Sprintf("lines[%d]", i)
		switch {
		case line.IngredientID == uuid.Nil:
			return Count{}, &ValidationError{Field: field + ".ingredientId", Message: "is required"}
		case seen[line.IngredientID]:
			return Count{}, &ValidationError{Field: field + ".ingredientId", Message: "is listed twice"}
		case line.Quantity < 0:
			return Count{}, &ValidationError{Field: field + ".quantity", Message: "must not be negative"}
		case line.Quantity > MaxQuantity:
			return Count{}, &ValidationError{Field: field + ".quantity", Message: fmt.Sprintf("must be at most %d", MaxQuantity)}
		}
		seen[line.IngredientID] = true
	}
	// A copy, so the caller changing its slice later doesn't change the count.
	return Count{
		TenantID:   tenantID,
		LocationID: locationID,
		Lines:      append([]CountLine(nil), lines...),
		CountedAt:  countedAt,
	}, nil
}

// ValidationError is input that breaks a business rule. Field names the
// input it's about.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	return e.Field + ": " + e.Message
}
