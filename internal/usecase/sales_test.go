package usecase

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
)

var (
	cappuccino = uuid.MustParse("0193f3c2-3333-7000-8000-000000000001")
	milk       = uuid.MustParse("0193f3c2-2222-7000-8000-000000000002")
	eventID    = uuid.MustParse("0193f3c2-7777-7000-8000-000000000001")
)

// fakeSaleRepo keeps the processed events in memory, like the
// processed_events table.
type fakeSaleRepo struct {
	processed map[uuid.UUID]bool
	applied   []domain.SaleDeduction
	err       error
}

func (f *fakeSaleRepo) IsProcessed(_ context.Context, id uuid.UUID) (bool, error) {
	return f.processed[id], f.err
}

func (f *fakeSaleRepo) ApplySale(_ context.Context, deduction domain.SaleDeduction) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if f.processed[deduction.EventID] {
		return false, nil
	}
	f.processed[deduction.EventID] = true
	f.applied = append(f.applied, deduction)
	return true, nil
}

// fakeCatalog has the cappuccino, recipe version 1: 18 g coffee, 150 ml milk.
type fakeCatalog struct {
	asked   []uuid.UUID // the tenant of each call
	err     error
	missing bool // answer ErrRecipeNotFound
}

func (f *fakeCatalog) Recipe(ctx context.Context, productID uuid.UUID, version int) (domain.Recipe, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return domain.Recipe{}, err
	}
	f.asked = append(f.asked, tenantID)
	switch {
	case f.err != nil:
		return domain.Recipe{}, f.err
	case f.missing || productID != cappuccino || version != 1:
		return domain.Recipe{}, ErrRecipeNotFound
	}
	return domain.Recipe{ProductID: cappuccino, Version: 1, Lines: []domain.RecipeLine{
		{IngredientID: coffee, Quantity: 18},
		{IngredientID: milk, Quantity: 150},
	}}, nil
}

func twoCappuccinos() domain.SaleCompleted {
	return domain.SaleCompleted{
		EventID:    eventID,
		OccurredAt: time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC),
		TenantID:   tenantA,
		LocationID: location1,
		SaleID:     uuid.MustParse("0193f3c2-6666-7000-8000-000000000001"),
		Lines:      []domain.SaleLine{{ProductID: cappuccino, Quantity: 2, RecipeVersion: 1}},
	}
}

func newTestSales() (*Sales, *fakeSaleRepo, *fakeCatalog) {
	repo := &fakeSaleRepo{processed: map[uuid.UUID]bool{}}
	catalog := &fakeCatalog{}
	return NewSales(repo, catalog), repo, catalog
}

func TestApplyDeductsTheRecipe(t *testing.T) {
	sales, repo, catalog := newTestSales()
	result, err := sales.Apply(context.Background(), twoCappuccinos())
	if err != nil || result != Applied {
		t.Fatalf("got %q, %v; want applied", result, err)
	}
	if len(repo.applied) != 1 {
		t.Fatalf("applied %d deductions, want 1", len(repo.applied))
	}
	want := map[uuid.UUID]int64{coffee: 36, milk: 300}
	if got := repo.applied[0]; !maps.Equal(got.Used, want) || got.LocationID != location1 || got.TenantID != tenantA {
		t.Errorf("deduction = %+v, want %v at location 1 of tenant A", got, want)
	}
	// Catalog was asked as the event's tenant.
	if len(catalog.asked) != 1 || catalog.asked[0] != tenantA {
		t.Errorf("catalog asked as %v, want tenant A", catalog.asked)
	}
}

func TestApplyTheSameEventTwiceDeductsOnce(t *testing.T) {
	sales, repo, catalog := newTestSales()
	sales.Apply(context.Background(), twoCappuccinos())

	// The second time, even while catalog is down, it's acknowledged.
	catalog.err = ErrCatalogUnavailable
	result, err := sales.Apply(context.Background(), twoCappuccinos())
	if err != nil || result != Duplicate {
		t.Errorf("got %q, %v; want duplicate", result, err)
	}
	if len(repo.applied) != 1 {
		t.Errorf("applied %d times, want once", len(repo.applied))
	}
}

func TestApplyAsksForEachRecipeOnce(t *testing.T) {
	sales, repo, catalog := newTestSales()
	sale := twoCappuccinos()
	// The schema allows each product once per sale, but if it did repeat,
	// both lines count and catalog is asked once.
	sale.Lines = append(sale.Lines, domain.SaleLine{ProductID: cappuccino, Quantity: 1, RecipeVersion: 1})
	if _, err := sales.Apply(context.Background(), sale); err != nil {
		t.Fatal(err)
	}
	if len(catalog.asked) != 1 || repo.applied[0].Used[milk] != 450 {
		t.Errorf("asked catalog %d times and used %d ml milk; want once and 450", len(catalog.asked), repo.applied[0].Used[milk])
	}
}

func TestApplyErrorsSayWhetherToRetry(t *testing.T) {
	invalid := twoCappuccinos()
	invalid.Lines[0].Quantity = 0

	tests := []struct {
		name  string
		setup func(*fakeSaleRepo, *fakeCatalog)
		sale  domain.SaleCompleted
		check func(error) bool
	}{
		{"invalid event", func(*fakeSaleRepo, *fakeCatalog) {}, invalid, func(err error) bool {
			var v *domain.ValidationError
			return errors.As(err, &v)
		}},
		{"unknown recipe", func(_ *fakeSaleRepo, c *fakeCatalog) { c.missing = true }, twoCappuccinos(), func(err error) bool {
			return errors.Is(err, ErrRecipeNotFound)
		}},
		{"catalog down", func(_ *fakeSaleRepo, c *fakeCatalog) { c.err = ErrCatalogUnavailable }, twoCappuccinos(), func(err error) bool {
			return errors.Is(err, ErrCatalogUnavailable)
		}},
		{"database down", func(r *fakeSaleRepo, _ *fakeCatalog) { r.err = errors.New("connection refused") }, twoCappuccinos(), func(err error) bool {
			return err != nil
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sales, repo, catalog := newTestSales()
			test.setup(repo, catalog)
			_, err := sales.Apply(context.Background(), test.sale)
			if !test.check(err) {
				t.Errorf("err = %v", err)
			}
			if len(repo.applied) != 0 {
				t.Error("the stock changed")
			}
		})
	}
}
