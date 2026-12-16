package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

var (
	tenantA    = uuid.MustParse("0193f3c2-1111-7000-8000-00000000000a")
	cappuccino = uuid.MustParse("0193f3c2-3333-7000-8000-000000000001")
	unknown    = uuid.MustParse("0193f3c2-3333-7000-8000-0000000000ff")
	coffee     = uuid.MustParse("0193f3c2-2222-7000-8000-000000000001")
	milk       = uuid.MustParse("0193f3c2-2222-7000-8000-000000000002")
)

// fakeCatalog is a small catalog-service with one product, the cappuccino,
// whose recipe has versions 1 and 2. It answers like the real one,
// including 400 without a tenant, and records the URLs it was asked for.
type fakeCatalog struct {
	mu   sync.Mutex
	urls []string

	status int           // when set, every recipe answers this
	body   string        // when set, every recipe answers 200 with this body
	delay  time.Duration // wait before answering
}

func (f *fakeCatalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.urls = append(f.urls, r.URL.String())
	f.mu.Unlock()

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-r.Context().Done():
			return
		}
	}
	if r.Header.Get("X-Tenant-ID") != tenantA.String() {
		http.Error(w, `{"title":"Bad Request","status":400,"detail":"the X-Tenant-ID header is required"}`, http.StatusBadRequest)
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products/{id}/recipe", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case f.status != 0:
			w.WriteHeader(f.status)
			return
		case f.body != "":
			fmt.Fprint(w, f.body)
			return
		}
		// Version 1: 18 g coffee and 150 ml milk. Version 2 uses more milk.
		milkPerCup := map[string]int{"1": 150, "2": 200}[r.URL.Query().Get("version")]
		if r.PathValue("id") != cappuccino.String() || milkPerCup == 0 {
			http.Error(w, `{"title":"Not Found","status":404,"detail":"recipe not found"}`, http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{
			"id": "0193f3c2-4444-7000-8000-000000000001",
			"productId": %q,
			"version": %s,
			"lines": [
				{"ingredientId": %q, "ingredientName": "Coffee beans", "unit": "g", "quantity": 18},
				{"ingredientId": %q, "ingredientName": "Milk", "unit": "ml", "quantity": %d}
			],
			"createdAt": "2026-12-14T09:00:00Z"
		}`, cappuccino, r.URL.Query().Get("version"), coffee, milk, milkPerCup)
	})
	mux.ServeHTTP(w, r)
}

func (f *fakeCatalog) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.urls...)
}

// start runs the fake catalog and returns a client for it.
func start(t *testing.T, fake *fakeCatalog) *Client {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return NewClient(server.URL, time.Second)
}

func asTenant() context.Context {
	return tenant.WithID(context.Background(), tenantA)
}

func TestRecipeReturnsTheAskedVersion(t *testing.T) {
	fake := &fakeCatalog{}
	client := start(t, fake)

	for version, wantMilk := range map[int]int64{1: 150, 2: 200} {
		got, err := client.Recipe(asTenant(), cappuccino, version)
		if err != nil {
			t.Fatalf("version %d: %v", version, err)
		}
		if got.ProductID != cappuccino || got.Version != version || len(got.Lines) != 2 {
			t.Fatalf("version %d: got %+v", version, got)
		}
		want := []domain.RecipeLine{{IngredientID: coffee, Quantity: 18}, {IngredientID: milk, Quantity: wantMilk}}
		if got.Lines[0] != want[0] || got.Lines[1] != want[1] {
			t.Errorf("version %d: lines = %+v, want %+v", version, got.Lines, want)
		}
	}
}

func TestRecipeAsksForTheVersionExplicitly(t *testing.T) {
	fake := &fakeCatalog{}
	if _, err := start(t, fake).Recipe(asTenant(), cappuccino, 1); err != nil {
		t.Fatal(err)
	}
	want := "/products/" + cappuccino.String() + "/recipe?version=1"
	if asked := fake.asked(); len(asked) != 1 || asked[0] != want {
		t.Errorf("asked %v, want [%s]", asked, want)
	}
}

func TestRecipeNotFound(t *testing.T) {
	client := start(t, &fakeCatalog{})
	for _, test := range []struct {
		name    string
		product uuid.UUID
		version int
	}{
		{"unknown product", unknown, 1},
		{"unknown version", cappuccino, 9},
	} {
		_, err := client.Recipe(asTenant(), test.product, test.version)
		if !errors.Is(err, usecase.ErrRecipeNotFound) {
			t.Errorf("%s: err = %v, want ErrRecipeNotFound", test.name, err)
		}
		if errors.Is(err, usecase.ErrCatalogUnavailable) {
			t.Errorf("%s: a 404 must not be retried as unavailable", test.name)
		}
	}
}

func TestRecipeWhenCatalogFails(t *testing.T) {
	recipe := func(productID uuid.UUID, version int, lines string) string {
		return fmt.Sprintf(`{"productId": %q, "version": %d, "lines": [%s]}`, productID, version, lines)
	}
	goodLine := fmt.Sprintf(`{"ingredientId": %q, "quantity": 18}`, coffee)
	tests := []struct {
		name            string
		fake            *fakeCatalog
		wantUnavailable bool
	}{
		{"500", &fakeCatalog{status: http.StatusInternalServerError}, true},
		{"503", &fakeCatalog{status: http.StatusServiceUnavailable}, true},
		{"not JSON", &fakeCatalog{body: `<html>`}, true},
		{"other product", &fakeCatalog{body: recipe(unknown, 1, goodLine)}, true},
		{"other version", &fakeCatalog{body: recipe(cappuccino, 2, goodLine)}, true},
		{"no lines", &fakeCatalog{body: recipe(cappuccino, 1, "")}, true},
		{"zero quantity", &fakeCatalog{body: recipe(cappuccino, 1, fmt.Sprintf(`{"ingredientId": %q, "quantity": 0}`, coffee))}, true},
		{"no ingredient", &fakeCatalog{body: recipe(cappuccino, 1, `{"quantity": 18}`)}, true},
		// A 400 means inventory sent a bad request: a bug, not an outage.
		{"400", &fakeCatalog{status: http.StatusBadRequest}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := start(t, test.fake).Recipe(asTenant(), cappuccino, 1)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := errors.Is(err, usecase.ErrCatalogUnavailable); got != test.wantUnavailable {
				t.Errorf("errors.Is(ErrCatalogUnavailable) = %v, want %v; err = %v", got, test.wantUnavailable, err)
			}
		})
	}
}

func TestRecipeWhenCatalogIsDown(t *testing.T) {
	server := httptest.NewServer(&fakeCatalog{})
	server.Close() // nothing listens on that port any more
	_, err := NewClient(server.URL, time.Second).Recipe(asTenant(), cappuccino, 1)
	if !errors.Is(err, usecase.ErrCatalogUnavailable) {
		t.Errorf("err = %v, want ErrCatalogUnavailable", err)
	}
}

// A slow catalog must not hold up the consumer: after the timeout the lookup
// fails with ErrCatalogUnavailable and the sale is retried later.
func TestRecipeGivesUpAfterTheTimeout(t *testing.T) {
	server := httptest.NewServer(&fakeCatalog{delay: 5 * time.Second})
	t.Cleanup(server.Close)
	client := NewClient(server.URL, 50*time.Millisecond)

	started := time.Now()
	_, err := client.Recipe(asTenant(), cappuccino, 1)
	if !errors.Is(err, usecase.ErrCatalogUnavailable) {
		t.Errorf("err = %v, want ErrCatalogUnavailable", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("took %v, want about the 50ms timeout", elapsed)
	}
}

// Without the tenant the fake (like the real catalog) answers 400, so the
// other tests only pass because the client sends X-Tenant-ID.
func TestRecipeNeedsATenant(t *testing.T) {
	fake := &fakeCatalog{}
	_, err := start(t, fake).Recipe(context.Background(), cappuccino, 1)
	if !errors.Is(err, tenant.ErrMissing) {
		t.Errorf("err = %v, want tenant.ErrMissing", err)
	}
	if len(fake.asked()) != 0 {
		t.Error("asked catalog without a tenant")
	}
}

func TestRecipeRejectsVersionZero(t *testing.T) {
	fake := &fakeCatalog{}
	if _, err := start(t, fake).Recipe(asTenant(), cappuccino, 0); err == nil {
		t.Error("expected an error")
	}
	if len(fake.asked()) != 0 {
		t.Error("asked catalog for version 0")
	}
}

func TestBaseURLMayEndWithASlash(t *testing.T) {
	server := httptest.NewServer(&fakeCatalog{})
	t.Cleanup(server.Close)
	got, err := NewClient(server.URL+"/", time.Second).Recipe(asTenant(), cappuccino, 1)
	if err != nil || got.Version != 1 {
		t.Errorf("got %+v, err %v; want version 1", got, err)
	}
}
