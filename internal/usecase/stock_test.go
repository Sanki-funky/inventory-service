package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
)

// fakeRepo records calls instead of using a database. The PostgreSQL
// adapter has its own tests against a real database.
type fakeRepo struct {
	counts       []domain.Count
	listedTenant uuid.UUID
	listedAt     uuid.UUID
	levels       []domain.StockLevel
	err          error
}

func (f *fakeRepo) RecordCount(_ context.Context, count domain.Count) ([]domain.CountedLine, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.counts = append(f.counts, count)
	var counted []domain.CountedLine
	for _, line := range count.Lines {
		counted = append(counted, domain.CountedLine{IngredientID: line.IngredientID, Quantity: line.Quantity, Difference: line.Quantity})
	}
	return counted, nil
}

func (f *fakeRepo) List(_ context.Context, tenantID, locationID uuid.UUID) ([]domain.StockLevel, error) {
	f.listedTenant, f.listedAt = tenantID, locationID
	return f.levels, f.err
}

var (
	tenantA   = uuid.MustParse("0193f3c2-1111-7000-8000-00000000000a")
	location1 = uuid.MustParse("0193f3c2-5555-7000-8000-000000000001")
	coffee    = uuid.MustParse("0193f3c2-2222-7000-8000-000000000001")
)

func newTestStock(repo *fakeRepo) *Stock {
	s := NewStock(repo)
	// Nanoseconds and a non-UTC zone, to check Count normalizes both.
	s.now = func() time.Time { return time.Date(2026, 12, 16, 10, 0, 0, 123456789, time.FixedZone("CET", 3600)) }
	return s
}

func TestCountRecordsForTheContextTenant(t *testing.T) {
	repo := &fakeRepo{}
	ctx := tenant.WithID(context.Background(), tenantA)

	got, err := newTestStock(repo).Count(ctx, CountInput{
		LocationID: location1,
		Lines:      []domain.CountLine{{IngredientID: coffee, Quantity: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantTime := time.Date(2026, 12, 16, 9, 0, 0, 123456000, time.UTC)
	if got.LocationID != location1 || !got.CountedAt.Equal(wantTime) || got.CountedAt.Location() != time.UTC {
		t.Errorf("result = %+v, want location 1 counted at %s", got, wantTime)
	}
	if len(got.Lines) != 1 || got.Lines[0].Quantity != 1000 {
		t.Errorf("lines = %+v", got.Lines)
	}
	if len(repo.counts) != 1 || repo.counts[0].TenantID != tenantA || !repo.counts[0].CountedAt.Equal(wantTime) {
		t.Errorf("saved %+v, want one count of tenant A", repo.counts)
	}
}

func TestCountNeedsATenant(t *testing.T) {
	repo := &fakeRepo{}
	_, err := newTestStock(repo).Count(context.Background(), CountInput{
		LocationID: location1,
		Lines:      []domain.CountLine{{IngredientID: coffee, Quantity: 1}},
	})
	if !errors.Is(err, tenant.ErrMissing) {
		t.Errorf("err = %v, want tenant.ErrMissing", err)
	}
	if len(repo.counts) != 0 {
		t.Error("saved a count without a tenant")
	}
}

func TestCountDoesNotSaveInvalidInput(t *testing.T) {
	repo := &fakeRepo{}
	ctx := tenant.WithID(context.Background(), tenantA)
	_, err := newTestStock(repo).Count(ctx, CountInput{LocationID: location1})
	var invalid *domain.ValidationError
	if !errors.As(err, &invalid) {
		t.Errorf("err = %v, want a ValidationError", err)
	}
	if len(repo.counts) != 0 {
		t.Error("saved an invalid count")
	}
}

func TestListAsksForTheContextTenant(t *testing.T) {
	repo := &fakeRepo{levels: []domain.StockLevel{{IngredientID: coffee, Quantity: 5}}}
	ctx := tenant.WithID(context.Background(), tenantA)
	got, err := newTestStock(repo).List(ctx, location1)
	if err != nil {
		t.Fatal(err)
	}
	if repo.listedTenant != tenantA || repo.listedAt != location1 || len(got) != 1 {
		t.Errorf("listed tenant %s at %s and got %v", repo.listedTenant, repo.listedAt, got)
	}
}

func TestListNeedsATenantAndALocation(t *testing.T) {
	s := newTestStock(&fakeRepo{})
	if _, err := s.List(context.Background(), location1); !errors.Is(err, tenant.ErrMissing) {
		t.Errorf("err = %v, want tenant.ErrMissing", err)
	}
	var invalid *domain.ValidationError
	if _, err := s.List(tenant.WithID(context.Background(), tenantA), uuid.Nil); !errors.As(err, &invalid) {
		t.Errorf("err = %v, want a ValidationError", err)
	}
}
