// Package events reads the events other services publish into domain types.
// The JSON shapes are the publishers' contracts, such as sales-service's
// api/events/sales.completed.v1.schema.json.
package events

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

// saleCompletedV1 is sales.completed, schema version 1. Fields inventory
// doesn't use (unitPriceCents) are left out; unknown fields are ignored, so
// sales can add optional fields without breaking inventory.
type saleCompletedV1 struct {
	EventID       uuid.UUID `json:"eventId"`
	EventType     string    `json:"eventType"`
	SchemaVersion int       `json:"schemaVersion"`
	OccurredAt    time.Time `json:"occurredAt"`
	TenantID      uuid.UUID `json:"tenantId"`
	LocationID    uuid.UUID `json:"locationId"`
	SaleID        uuid.UUID `json:"saleId"`
	Lines         []struct {
		ProductID     uuid.UUID `json:"productId"`
		Quantity      int       `json:"quantity"`
		RecipeVersion int       `json:"recipeVersion"`
	} `json:"lines"`
}

// InvalidEventError means a message can't be read as the event it claims to
// be. Delivering it again won't change that.
type InvalidEventError struct {
	Reason string
}

func (e *InvalidEventError) Error() string {
	return "invalid event: " + e.Reason
}

// DecodeSaleCompleted reads a sales.completed message and checks it. It
// returns an *InvalidEventError or a *domain.ValidationError for a message
// that can never be applied.
func DecodeSaleCompleted(data []byte) (domain.SaleCompleted, error) {
	var event saleCompletedV1
	if err := json.Unmarshal(data, &event); err != nil {
		return domain.SaleCompleted{}, &InvalidEventError{Reason: fmt.Sprintf("not sales.completed JSON: %v", err)}
	}
	if event.EventType != domain.SaleCompletedSubject {
		return domain.SaleCompleted{}, &InvalidEventError{Reason: fmt.Sprintf("eventType is %q, want %q", event.EventType, domain.SaleCompletedSubject)}
	}
	// A new schema version is a breaking change; sales publishes both
	// versions until every consumer reads the new one.
	if event.SchemaVersion != 1 {
		return domain.SaleCompleted{}, &InvalidEventError{Reason: fmt.Sprintf("schemaVersion %d is not supported, only 1", event.SchemaVersion)}
	}

	sale := domain.SaleCompleted{
		EventID:    event.EventID,
		OccurredAt: event.OccurredAt.UTC(),
		TenantID:   event.TenantID,
		LocationID: event.LocationID,
		SaleID:     event.SaleID,
		Lines:      make([]domain.SaleLine, 0, len(event.Lines)),
	}
	for _, line := range event.Lines {
		sale.Lines = append(sale.Lines, domain.SaleLine{
			ProductID:     line.ProductID,
			Quantity:      line.Quantity,
			RecipeVersion: line.RecipeVersion,
		})
	}
	if err := sale.Validate(); err != nil {
		return domain.SaleCompleted{}, err
	}
	return sale, nil
}
