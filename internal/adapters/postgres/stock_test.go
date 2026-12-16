package postgres

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/migrations"
)

// newStockRepo returns a repository on a fresh, migrated test database.
func newStockRepo(t *testing.T) (*StockRepository, *pgxpool.Pool) {
	t.Helper()
	databaseURL := newTestDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, databaseURL, migrations.FS, discardLogger()); err != nil {
		t.Fatal(err)
	}
	pool, err := Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return NewStockRepository(pool), pool
}

func newCount(t *testing.T, tenantID, locationID uuid.UUID, lines ...domain.CountLine) domain.Count {
	t.Helper()
	count, err := domain.NewCount(tenantID, locationID, lines, time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func recordCount(t *testing.T, repo *StockRepository, count domain.Count) []domain.CountedLine {
	t.Helper()
	counted, err := repo.RecordCount(context.Background(), count)
	if err != nil {
		t.Fatal(err)
	}
	return counted
}

func quantities(t *testing.T, repo *StockRepository, tenantID, locationID uuid.UUID) map[uuid.UUID]int64 {
	t.Helper()
	levels, err := repo.List(context.Background(), tenantID, locationID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]int64{}
	for _, level := range levels {
		got[level.IngredientID] = level.Quantity
	}
	return got
}

func TestCountSetsTheStockAndReportsTheDifference(t *testing.T) {
	repo, pool := newStockRepo(t)
	tenantID, locationID, coffee, milk := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	counted := recordCount(t, repo, newCount(t, tenantID, locationID,
		domain.CountLine{IngredientID: coffee, Quantity: 1000},
		domain.CountLine{IngredientID: milk, Quantity: 2000}))
	if counted[0].IngredientID != coffee || counted[0].Difference != 1000 || counted[1].Difference != 2000 {
		t.Errorf("first count = %+v, want the whole quantities as differences, in request order", counted)
	}

	counted = recordCount(t, repo, newCount(t, tenantID, locationID, domain.CountLine{IngredientID: milk, Quantity: 1800}))
	if counted[0].Quantity != 1800 || counted[0].Difference != -200 {
		t.Errorf("second count = %+v, want milk 1800 with a difference of -200", counted)
	}

	got := quantities(t, repo, tenantID, locationID)
	if got[coffee] != 1000 || got[milk] != 1800 || len(got) != 2 {
		t.Errorf("stock = %v, want coffee 1000 and milk 1800", got)
	}

	// The movements add up to the stock level: the history and the current
	// stock agree.
	var sum int64
	err := pool.QueryRow(context.Background(),
		`SELECT sum(quantity_delta) FROM stock_movements
		 WHERE tenant_id = $1 AND location_id = $2 AND ingredient_id = $3 AND kind = 'count'`,
		tenantID, locationID, milk).Scan(&sum)
	if err != nil || sum != 1800 {
		t.Errorf("milk movements sum to %d (%v), want 1800", sum, err)
	}
}

func TestStockIsSeparatePerTenantAndLocation(t *testing.T) {
	repo, _ := newStockRepo(t)
	tenantA, tenantB, location1, location2, coffee := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()

	recordCount(t, repo, newCount(t, tenantA, location1, domain.CountLine{IngredientID: coffee, Quantity: 10}))
	recordCount(t, repo, newCount(t, tenantA, location2, domain.CountLine{IngredientID: coffee, Quantity: 20}))
	recordCount(t, repo, newCount(t, tenantB, location1, domain.CountLine{IngredientID: coffee, Quantity: 30}))

	for _, test := range []struct {
		tenant, location uuid.UUID
		want             int64
	}{{tenantA, location1, 10}, {tenantA, location2, 20}, {tenantB, location1, 30}} {
		got := quantities(t, repo, test.tenant, test.location)
		if len(got) != 1 || got[coffee] != test.want {
			t.Errorf("stock = %v, want coffee %d", got, test.want)
		}
	}
}

func TestListReturnsNothingForANewLocation(t *testing.T) {
	repo, _ := newStockRepo(t)
	got, err := repo.List(context.Background(), uuid.New(), uuid.New())
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want no stock and no error", got, err)
	}
}

// Counts of the same ingredients at the same time, listed in opposite
// orders, must neither deadlock nor lose a movement: the differences of all
// counts still add up to the final stock.
func TestConcurrentCountsStayConsistent(t *testing.T) {
	repo, pool := newStockRepo(t)
	tenantID, locationID, coffee, milk := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		lines := []domain.CountLine{{IngredientID: coffee, Quantity: int64(i)}, {IngredientID: milk, Quantity: int64(i)}}
		if i%2 == 1 {
			lines[0], lines[1] = lines[1], lines[0]
		}
		count := newCount(t, tenantID, locationID, lines...)
		wg.Go(func() {
			_, err := repo.RecordCount(context.Background(), count)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got := quantities(t, repo, tenantID, locationID)
	for _, ingredient := range []uuid.UUID{coffee, milk} {
		var sum int64
		err := pool.QueryRow(context.Background(),
			`SELECT sum(quantity_delta) FROM stock_movements WHERE tenant_id = $1 AND ingredient_id = $2`,
			tenantID, ingredient).Scan(&sum)
		if err != nil || sum != got[ingredient] {
			t.Errorf("movements sum to %d (%v), stock level is %d; they must match", sum, err, got[ingredient])
		}
	}
}

// The CHECK constraint is a second line of defence: only a count may have a
// delta of 0.
func TestDatabaseRejectsAZeroSaleMovement(t *testing.T) {
	_, pool := newStockRepo(t)
	_, err := pool.Exec(context.Background(),
		`INSERT INTO stock_movements (tenant_id, location_id, ingredient_id, kind, quantity_delta, occurred_at)
		 VALUES ($1, $2, $3, 'sale', 0, now())`,
		uuid.New(), uuid.New(), uuid.New())
	if err == nil {
		t.Error("a sale movement of 0 was accepted")
	}
}
