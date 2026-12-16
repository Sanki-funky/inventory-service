package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	tenantID   = uuid.MustParse("0193f3c2-1111-7000-8000-00000000000a")
	locationID = uuid.MustParse("0193f3c2-5555-7000-8000-000000000001")
	coffee     = uuid.MustParse("0193f3c2-2222-7000-8000-000000000001")
	milk       = uuid.MustParse("0193f3c2-2222-7000-8000-000000000002")
	countedAt  = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
)

func TestNewCountAcceptsValidInput(t *testing.T) {
	lines := []CountLine{{coffee, 1000}, {milk, 0}}
	count, err := NewCount(tenantID, locationID, lines, countedAt)
	if err != nil {
		t.Fatal(err)
	}
	if count.TenantID != tenantID || count.LocationID != locationID || !count.CountedAt.Equal(countedAt) || len(count.Lines) != 2 {
		t.Errorf("count = %+v", count)
	}
	// The count keeps its own copy of the lines.
	lines[0].Quantity = 5
	if count.Lines[0].Quantity != 1000 {
		t.Error("changing the input changed the count")
	}
}

func TestNewCountRejectsInvalidInput(t *testing.T) {
	tooMany := make([]CountLine, MaxCountLines+1)
	for i := range tooMany {
		tooMany[i] = CountLine{IngredientID: uuid.New(), Quantity: 1}
	}
	tests := []struct {
		name     string
		location uuid.UUID
		lines    []CountLine
		want     string
	}{
		{"no location", uuid.Nil, []CountLine{{coffee, 1}}, "locationId: is required"},
		{"no lines", locationID, nil, "lines: must have at least one line"},
		{"too many lines", locationID, tooMany, "lines: must have at most 500 lines"},
		{"no ingredient", locationID, []CountLine{{coffee, 1}, {uuid.Nil, 1}}, "lines[1].ingredientId: is required"},
		{"listed twice", locationID, []CountLine{{coffee, 1}, {milk, 1}, {coffee, 2}}, "lines[2].ingredientId: is listed twice"},
		{"negative", locationID, []CountLine{{coffee, -1}}, "lines[0].quantity: must not be negative"},
		{"too much", locationID, []CountLine{{coffee, MaxQuantity + 1}}, "lines[0].quantity: must be at most"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewCount(tenantID, test.location, test.lines, countedAt)
			var invalid *ValidationError
			if !errors.As(err, &invalid) || !strings.HasPrefix(err.Error(), test.want) {
				t.Errorf("err = %v, want a ValidationError %q", err, test.want)
			}
		})
	}
}
