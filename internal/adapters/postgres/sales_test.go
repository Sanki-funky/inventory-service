package postgres

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

func newDeduction(tenantID, locationID uuid.UUID, used map[uuid.UUID]int64) domain.SaleDeduction {
	return domain.SaleDeduction{
		EventID:    uuid.New(),
		TenantID:   tenantID,
		LocationID: locationID,
		OccurredAt: time.Now().UTC().Truncate(time.Microsecond),
		Used:       used,
	}
}

func TestApplySaleLowersTheStock(t *testing.T) {
	stock, pool := newStockRepo(t)
	sales := NewSaleRepository(pool)
	ctx := context.Background()
	tenantID, locationID, coffee, milk := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	recordCount(t, stock, newCount(t, tenantID, locationID,
		domain.CountLine{IngredientID: coffee, Quantity: 1000},
		domain.CountLine{IngredientID: milk, Quantity: 2000}))

	deduction := newDeduction(tenantID, locationID, map[uuid.UUID]int64{coffee: 36, milk: 300})
	applied, err := sales.ApplySale(ctx, deduction)
	if err != nil || !applied {
		t.Fatalf("got %v, %v; want applied", applied, err)
	}

	got := quantities(t, stock, tenantID, locationID)
	if got[coffee] != 964 || got[milk] != 1700 {
		t.Errorf("stock = %v, want coffee 964 and milk 1700", got)
	}
	processed, err := sales.IsProcessed(ctx, deduction.EventID)
	if err != nil || !processed {
		t.Errorf("IsProcessed = %v, %v; want true", processed, err)
	}

	// The sale's movements point at the event.
	var count int
	err = pool.QueryRow(ctx,
		`SELECT count(*) FROM stock_movements WHERE source_event_id = $1 AND kind = 'sale' AND quantity_delta < 0`,
		deduction.EventID).Scan(&count)
	if err != nil || count != 2 {
		t.Errorf("%d sale movements (%v), want 2", count, err)
	}
}

func TestApplySaleTwiceDeductsOnce(t *testing.T) {
	stock, pool := newStockRepo(t)
	sales := NewSaleRepository(pool)
	tenantID, locationID, coffee := uuid.New(), uuid.New(), uuid.New()
	recordCount(t, stock, newCount(t, tenantID, locationID, domain.CountLine{IngredientID: coffee, Quantity: 100}))

	deduction := newDeduction(tenantID, locationID, map[uuid.UUID]int64{coffee: 18})
	if applied, err := sales.ApplySale(context.Background(), deduction); err != nil || !applied {
		t.Fatalf("first: %v, %v", applied, err)
	}
	if applied, err := sales.ApplySale(context.Background(), deduction); err != nil || applied {
		t.Fatalf("second: %v, %v; want not applied", applied, err)
	}
	if got := quantities(t, stock, tenantID, locationID); got[coffee] != 82 {
		t.Errorf("coffee = %d, want 82", got[coffee])
	}
}

// Two deliveries of one event at the same moment: the primary key of
// processed_events lets only one of them through.
func TestConcurrentDeliveriesDeductOnce(t *testing.T) {
	stock, pool := newStockRepo(t)
	sales := NewSaleRepository(pool)
	tenantID, locationID, coffee := uuid.New(), uuid.New(), uuid.New()
	deduction := newDeduction(tenantID, locationID, map[uuid.UUID]int64{coffee: 18})

	var wg sync.WaitGroup
	results := make(chan bool, 5)
	for range 5 {
		wg.Go(func() {
			applied, err := sales.ApplySale(context.Background(), deduction)
			if err != nil {
				t.Error(err)
			}
			results <- applied
		})
	}
	wg.Wait()
	close(results)
	appliedCount := 0
	for applied := range results {
		if applied {
			appliedCount++
		}
	}
	if appliedCount != 1 {
		t.Errorf("applied %d times, want once", appliedCount)
	}
	if got := quantities(t, stock, tenantID, locationID); got[coffee] != -18 {
		t.Errorf("coffee = %d, want -18", got[coffee])
	}
}

// A sale of an ingredient that was never counted still lowers the stock,
// below zero.
func TestApplySaleWithoutACountGoesNegative(t *testing.T) {
	stock, pool := newStockRepo(t)
	tenantID, locationID, milk := uuid.New(), uuid.New(), uuid.New()
	if _, err := NewSaleRepository(pool).ApplySale(context.Background(),
		newDeduction(tenantID, locationID, map[uuid.UUID]int64{milk: 150})); err != nil {
		t.Fatal(err)
	}
	if got := quantities(t, stock, tenantID, locationID); got[milk] != -150 {
		t.Errorf("milk = %d, want -150", got[milk])
	}
}
