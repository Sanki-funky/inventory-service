package events

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

// example is the example from sales-service's api/events/README.md, with an
// extra field sales might add later.
const example = `{
  "eventId": "0193f3c2-7777-7000-8000-000000000001",
  "eventType": "sales.completed",
  "schemaVersion": 1,
  "occurredAt": "2026-12-15T11:30:00+01:00",
  "tenantId": "0193f3c2-1111-7000-8000-00000000000a",
  "locationId": "0193f3c2-5555-7000-8000-000000000001",
  "saleId": "0193f3c2-6666-7000-8000-000000000001",
  "lines": [
    {"productId": "0193f3c2-3333-7000-8000-000000000001", "quantity": 2, "recipeVersion": 1, "unitPriceCents": 350}
  ],
  "cashierId": "added later; inventory ignores it"
}`

func TestDecodeSaleCompleted(t *testing.T) {
	got, err := DecodeSaleCompleted([]byte(example))
	if err != nil {
		t.Fatal(err)
	}
	want := domain.SaleCompleted{
		EventID:    uuid.MustParse("0193f3c2-7777-7000-8000-000000000001"),
		OccurredAt: time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC),
		TenantID:   uuid.MustParse("0193f3c2-1111-7000-8000-00000000000a"),
		LocationID: uuid.MustParse("0193f3c2-5555-7000-8000-000000000001"),
		SaleID:     uuid.MustParse("0193f3c2-6666-7000-8000-000000000001"),
		Lines: []domain.SaleLine{
			{ProductID: uuid.MustParse("0193f3c2-3333-7000-8000-000000000001"), Quantity: 2, RecipeVersion: 1},
		},
	}
	if got.EventID != want.EventID || !got.OccurredAt.Equal(want.OccurredAt) || got.OccurredAt.Location() != time.UTC ||
		got.TenantID != want.TenantID || got.LocationID != want.LocationID || got.SaleID != want.SaleID ||
		len(got.Lines) != 1 || got.Lines[0] != want.Lines[0] {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestDecodeRejectsMessagesThatCanNeverApply(t *testing.T) {
	tests := []struct {
		name, body string
		invalid    bool // *InvalidEventError, else *domain.ValidationError
	}{
		{"not JSON", `sale!`, true},
		{"wrong type", strings.Replace(example, `"sales.completed"`, `"sales.cancelled"`, 1), true},
		{"newer schema", strings.Replace(example, `"schemaVersion": 1`, `"schemaVersion": 2`, 1), true},
		{"bad UUID", strings.Replace(example, `"0193f3c2-1111-7000-8000-00000000000a"`, `"tenant-a"`, 1), true},
		{"zero quantity", strings.Replace(example, `"quantity": 2`, `"quantity": 0`, 1), false},
		{"no tenant", strings.Replace(example, `"tenantId": "0193f3c2-1111-7000-8000-00000000000a",`, ``, 1), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := DecodeSaleCompleted([]byte(test.body))
			var invalidEvent *InvalidEventError
			var invalidValue *domain.ValidationError
			if test.invalid && !errors.As(err, &invalidEvent) {
				t.Errorf("err = %v, want an InvalidEventError", err)
			}
			if !test.invalid && !errors.As(err, &invalidValue) {
				t.Errorf("err = %v, want a ValidationError", err)
			}
		})
	}
}
