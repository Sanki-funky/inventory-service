package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

// levelKey identifies one stock level, like the table's primary key.
type levelKey struct{ tenant, location, ingredient uuid.UUID }

// memoryRepo is an in-memory usecase.StockRepository, enough to test the
// HTTP layer without a database.
type memoryRepo struct {
	mu     sync.Mutex
	levels map[levelKey]domain.StockLevel
	counts int   // RecordCount calls that succeeded
	err    error // returned by every call when set
}

func newMemoryRepo() *memoryRepo {
	return &memoryRepo{levels: map[levelKey]domain.StockLevel{}}
}

func (m *memoryRepo) RecordCount(_ context.Context, count domain.Count) ([]domain.CountedLine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	var counted []domain.CountedLine
	for _, line := range count.Lines {
		key := levelKey{count.TenantID, count.LocationID, line.IngredientID}
		previous := m.levels[key].Quantity
		m.levels[key] = domain.StockLevel{IngredientID: line.IngredientID, Quantity: line.Quantity, UpdatedAt: count.CountedAt}
		counted = append(counted, domain.CountedLine{
			IngredientID: line.IngredientID,
			Quantity:     line.Quantity,
			Difference:   line.Quantity - previous,
		})
	}
	m.counts++
	return counted, nil
}

func (m *memoryRepo) List(_ context.Context, tenantID, locationID uuid.UUID) ([]domain.StockLevel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	var found []domain.StockLevel
	for key, level := range m.levels {
		if key.tenant == tenantID && key.location == locationID {
			found = append(found, level)
		}
	}
	return found, nil
}

const (
	tenantA   = "0193f3c2-1111-7000-8000-00000000000a"
	tenantB   = "0193f3c2-1111-7000-8000-00000000000b"
	location1 = "0193f3c2-5555-7000-8000-000000000001"
	location2 = "0193f3c2-5555-7000-8000-000000000002"
	coffee    = "0193f3c2-2222-7000-8000-000000000001"
	milk      = "0193f3c2-2222-7000-8000-000000000002"
)

// call sends a request as the given tenant; an empty tenant sends no header.
func (api testAPI) call(method, path, tenantID, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if tenantID != "" {
		request.Header.Set(TenantHeader, tenantID)
	}
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	api.handler.ServeHTTP(response, request)
	return response
}

func decode[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not the expected JSON: %v", response.Body.String(), err)
	}
	return body
}

func expectProblem(t *testing.T, response *httptest.ResponseRecorder, status int, detailContains string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status = %d, want %d; body %s", response.Code, status, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("Content-Type = %q, want application/problem+json", got)
	}
	body := decode[problem](t, response)
	if body.Status != status || !strings.Contains(body.Detail, detailContains) {
		t.Errorf("problem = %+v, want status %d and a detail containing %q", body, status, detailContains)
	}
}

const openingCount = `{"locationId": "` + location1 + `", "lines": [
	{"ingredientId": "` + coffee + `", "quantity": 1000},
	{"ingredientId": "` + milk + `", "quantity": 2000}
]}`

func TestCountSetsTheStock(t *testing.T) {
	api := newTestAPI()
	response := api.call(http.MethodPost, "/stock/counts", tenantA, openingCount)
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", response.Code, response.Body.String())
	}
	got := decode[countResponse](t, response)
	if got.LocationID.String() != location1 || got.CountedAt.IsZero() || len(got.Lines) != 2 {
		t.Fatalf("body = %+v", got)
	}
	// The first count is the opening stock: the whole quantity is new.
	if got.Lines[0].IngredientID.String() != coffee || got.Lines[0].Quantity != 1000 || got.Lines[0].Difference != 1000 {
		t.Errorf("coffee line = %+v, want 1000 with a difference of 1000", got.Lines[0])
	}

	// A second count reports what went missing.
	response = api.call(http.MethodPost, "/stock/counts", tenantA,
		`{"locationId": "`+location1+`", "lines": [{"ingredientId": "`+milk+`", "quantity": 1800}]}`)
	got = decode[countResponse](t, response)
	if len(got.Lines) != 1 || got.Lines[0].Quantity != 1800 || got.Lines[0].Difference != -200 {
		t.Errorf("lines = %+v, want milk 1800 with a difference of -200", got.Lines)
	}
}

func TestCountRejectsBadRequests(t *testing.T) {
	line := func(ingredient, quantity string) string {
		return `{"ingredientId": "` + ingredient + `", "quantity": ` + quantity + `}`
	}
	body := func(location string, lines ...string) string {
		return `{"locationId": "` + location + `", "lines": [` + strings.Join(lines, ",") + `]}`
	}
	tests := []struct {
		name, body string
		status     int
		detail     string
	}{
		{"not JSON", `locationId=x`, http.StatusBadRequest, "not valid JSON"},
		{"empty body", ``, http.StatusBadRequest, "invalid body"},
		{"unknown field", `{"location": "` + location1 + `"}`, http.StatusBadRequest, "location"},
		{"location not a UUID", body("bar-1", line(coffee, "5")), http.StatusBadRequest, "invalid body"},
		{"fractional quantity", body(location1, line(coffee, "1.5")), http.StatusBadRequest, "quantity must be a int64"},
		{"too large", `{"locationId": "` + strings.Repeat("a", maxBodyBytes) + `"}`, http.StatusBadRequest, "at most"},
		{"no location", `{"lines": [` + line(coffee, "5") + `]}`, http.StatusUnprocessableEntity, "locationId: is required"},
		{"no lines", body(location1), http.StatusUnprocessableEntity, "lines: must have at least one line"},
		{"no ingredient", `{"locationId": "` + location1 + `", "lines": [{"quantity": 5}]}`, http.StatusUnprocessableEntity, "lines[0].ingredientId: is required"},
		{"negative", body(location1, line(coffee, "-1")), http.StatusUnprocessableEntity, "lines[0].quantity: must not be negative"},
		{"listed twice", body(location1, line(coffee, "1"), line(coffee, "2")), http.StatusUnprocessableEntity, "lines[1].ingredientId: is listed twice"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			api := newTestAPI()
			expectProblem(t, api.call(http.MethodPost, "/stock/counts", tenantA, test.body), test.status, test.detail)
			if api.repo.counts != 0 {
				t.Error("a count was recorded")
			}
		})
	}
}

func TestListStock(t *testing.T) {
	api := newTestAPI()
	api.call(http.MethodPost, "/stock/counts", tenantA, openingCount)

	response := api.call(http.MethodGet, "/stock?locationId="+location1, tenantA, "")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", response.Code, response.Body.String())
	}
	got := decode[stockListResponse](t, response)
	quantities := map[string]int64{}
	for _, item := range got.Items {
		quantities[item.IngredientID.String()] = item.Quantity
	}
	if got.LocationID.String() != location1 || quantities[coffee] != 1000 || quantities[milk] != 2000 || len(quantities) != 2 {
		t.Errorf("body = %+v, want coffee 1000 and milk 2000 at location 1", got)
	}
}

func TestListStockIsAnEmptyArrayNotNull(t *testing.T) {
	response := newTestAPI().call(http.MethodGet, "/stock?locationId="+location1, tenantA, "")
	want := `{"locationId":"` + location1 + `","items":[]}`
	if strings.TrimSpace(response.Body.String()) != want {
		t.Errorf("body = %s, want %s", response.Body.String(), want)
	}
}

func TestListStockNeedsAValidLocation(t *testing.T) {
	api := newTestAPI()
	expectProblem(t, api.call(http.MethodGet, "/stock", tenantA, ""), http.StatusBadRequest, "is required")
	expectProblem(t, api.call(http.MethodGet, "/stock?locationId=bar-1", tenantA, ""), http.StatusBadRequest, "must be a UUID")
	expectProblem(t, api.call(http.MethodGet, "/stock?locationId=00000000-0000-0000-0000-000000000000", tenantA, ""),
		http.StatusUnprocessableEntity, "locationId: is required")
}

// Each tenant, and each location of a tenant, has its own stock.
func TestStockIsSeparatePerTenantAndLocation(t *testing.T) {
	api := newTestAPI()
	api.call(http.MethodPost, "/stock/counts", tenantA, openingCount)

	for _, test := range []struct{ name, tenantID, location string }{
		{"other tenant", tenantB, location1},
		{"other location", tenantA, location2},
	} {
		got := decode[stockListResponse](t, api.call(http.MethodGet, "/stock?locationId="+test.location, test.tenantID, ""))
		if len(got.Items) != 0 {
			t.Errorf("%s sees %+v, want no stock", test.name, got.Items)
		}
	}
}

func TestStockRoutesNeedATenant(t *testing.T) {
	tests := []struct{ name, tenantID, detail string }{
		{"missing", "", "is required"},
		{"not a UUID", "tenant-a", "must be a UUID"},
		{"nil UUID", "00000000-0000-0000-0000-000000000000", "must be a UUID"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			api := newTestAPI()
			expectProblem(t, api.call(http.MethodGet, "/stock?locationId="+location1, test.tenantID, ""), http.StatusBadRequest, test.detail)
			expectProblem(t, api.call(http.MethodPost, "/stock/counts", test.tenantID, openingCount), http.StatusBadRequest, test.detail)
			if api.repo.counts != 0 {
				t.Error("a count was recorded without a valid tenant")
			}
		})
	}
}

func TestHealthNeedsNoTenant(t *testing.T) {
	if response := newTestAPI().do(http.MethodGet, "/health/ready"); response.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", response.Code)
	}
}

func TestUnexpectedErrorsAreLoggedButNotShown(t *testing.T) {
	api := newTestAPI()
	api.repo.err = errors.New("connection to 10.0.0.7 refused")
	response := api.call(http.MethodGet, "/stock?locationId="+location1, tenantA, "")
	expectProblem(t, response, http.StatusInternalServerError, "something went wrong")
	if strings.Contains(response.Body.String(), "10.0.0.7") {
		t.Error("the response shows the internal error")
	}
	if !strings.Contains(api.logs.String(), "10.0.0.7") {
		t.Error("the internal error was not logged")
	}
}

func TestMetricsUseTheRoutePattern(t *testing.T) {
	api := newTestAPI()
	api.call(http.MethodGet, "/stock?locationId="+location1, tenantA, "")
	metrics := api.do(http.MethodGet, "/metrics").Body.String()
	if !strings.Contains(metrics, `http_requests_total{method="GET",route="/stock",status="200"} 1`) {
		t.Error("no request metric for the /stock route")
	}
}
