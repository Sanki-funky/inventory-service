package domain

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	cappuccino = uuid.MustParse("0193f3c2-3333-7000-8000-000000000001")
	espresso   = uuid.MustParse("0193f3c2-3333-7000-8000-000000000002")
)

func validSale() SaleCompleted {
	return SaleCompleted{
		EventID:    uuid.MustParse("0193f3c2-7777-7000-8000-000000000001"),
		OccurredAt: time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC),
		TenantID:   tenantID,
		LocationID: locationID,
		SaleID:     uuid.MustParse("0193f3c2-6666-7000-8000-000000000001"),
		Lines:      []SaleLine{{ProductID: cappuccino, Quantity: 2, RecipeVersion: 1}},
	}
}

func TestValidSaleIsValid(t *testing.T) {
	if err := validSale().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSaleValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*SaleCompleted)
		want   string
	}{
		{"no event id", func(s *SaleCompleted) { s.EventID = uuid.Nil }, "eventId: is required"},
		{"no tenant", func(s *SaleCompleted) { s.TenantID = uuid.Nil }, "tenantId: is required"},
		{"no location", func(s *SaleCompleted) { s.LocationID = uuid.Nil }, "locationId: is required"},
		{"no time", func(s *SaleCompleted) { s.OccurredAt = time.Time{} }, "occurredAt: is required"},
		{"no lines", func(s *SaleCompleted) { s.Lines = nil }, "lines: must have at least one line"},
		{"no product", func(s *SaleCompleted) { s.Lines[0].ProductID = uuid.Nil }, "lines[0].productId: is required"},
		{"zero quantity", func(s *SaleCompleted) { s.Lines[0].Quantity = 0 }, "lines[0].quantity: must be from 1"},
		{"negative quantity", func(s *SaleCompleted) { s.Lines[0].Quantity = -2 }, "lines[0].quantity: must be from 1"},
		{"huge quantity", func(s *SaleCompleted) { s.Lines[0].Quantity = MaxSaleQuantity + 1 }, "lines[0].quantity: must be from 1"},
		{"no recipe version", func(s *SaleCompleted) { s.Lines[0].RecipeVersion = 0 }, "lines[0].recipeVersion: must be 1 or more"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sale := validSale()
			test.change(&sale)
			err := sale.Validate()
			var invalid *ValidationError
			if !errors.As(err, &invalid) || !strings.HasPrefix(err.Error(), test.want) {
				t.Errorf("err = %v, want a ValidationError %q", err, test.want)
			}
		})
	}
}

// Two cappuccinos and one espresso: the coffee of both products adds up.
func TestSaleDeductionAddsUpEveryLine(t *testing.T) {
	sale := validSale()
	sale.Lines = append(sale.Lines, SaleLine{ProductID: espresso, Quantity: 1, RecipeVersion: 3})
	recipes := map[RecipeKey]Recipe{
		{cappuccino, 1}: {ProductID: cappuccino, Version: 1, Lines: []RecipeLine{{coffee, 18}, {milk, 150}}},
		{espresso, 3}:   {ProductID: espresso, Version: 3, Lines: []RecipeLine{{coffee, 9}}},
	}
	got, err := NewSaleDeduction(sale, recipes)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]int64{coffee: 2*18 + 9, milk: 300}
	if !maps.Equal(got.Used, want) {
		t.Errorf("used = %v, want %v", got.Used, want)
	}
	if got.EventID != sale.EventID || got.TenantID != tenantID || got.LocationID != locationID || !got.OccurredAt.Equal(sale.OccurredAt) {
		t.Errorf("deduction = %+v doesn't carry the sale's ids and time", got)
	}
}

func TestSaleDeductionNeedsEveryRecipe(t *testing.T) {
	recipes := map[RecipeKey]Recipe{
		// The right product, but another version.
		{cappuccino, 2}: {ProductID: cappuccino, Version: 2, Lines: []RecipeLine{{coffee, 18}}},
	}
	if _, err := NewSaleDeduction(validSale(), recipes); err == nil {
		t.Error("expected an error for the missing version 1")
	}
}
