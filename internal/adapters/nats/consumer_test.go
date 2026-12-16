package nats

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

const validEvent = `{
  "eventId": "0193f3c2-7777-7000-8000-000000000001",
  "eventType": "sales.completed",
  "schemaVersion": 1,
  "occurredAt": "2026-12-15T10:30:00Z",
  "tenantId": "0193f3c2-1111-7000-8000-00000000000a",
  "locationId": "0193f3c2-5555-7000-8000-000000000001",
  "saleId": "0193f3c2-6666-7000-8000-000000000001",
  "lines": [{"productId": "0193f3c2-3333-7000-8000-000000000001", "quantity": 2, "recipeVersion": 1, "unitPriceCents": 350}]
}`

// fakeSales answers Apply with a fixed result.
type fakeSales struct {
	result usecase.ApplyResult
	err    error
	calls  int
}

func (f *fakeSales) Apply(context.Context, domain.SaleCompleted) (usecase.ApplyResult, error) {
	f.calls++
	return f.result, f.err
}

func newTestConsumer(sales SaleApplier) (*SalesConsumer, *bytes.Buffer) {
	logs := &bytes.Buffer{}
	return &SalesConsumer{sales: sales, logger: slog.New(slog.NewJSONHandler(logs, nil))}, logs
}

func TestProcessDecidesTheAnswer(t *testing.T) {
	tests := []struct {
		name  string
		data  string
		sales *fakeSales
		want  action
	}{
		{"applied", validEvent, &fakeSales{result: usecase.Applied}, ack},
		{"duplicate", validEvent, &fakeSales{result: usecase.Duplicate}, ack},
		{"catalog down", validEvent, &fakeSales{err: fmt.Errorf("recipe: %w", usecase.ErrCatalogUnavailable)}, retry},
		{"database down", validEvent, &fakeSales{err: errors.New("connection refused")}, retry},
		{"unknown recipe", validEvent, &fakeSales{err: fmt.Errorf("recipe: %w", usecase.ErrRecipeNotFound)}, drop},
		{"invalid sale", validEvent, &fakeSales{err: &domain.ValidationError{Field: "lines", Message: "must have at least one line"}}, drop},
		{"not JSON", `{`, &fakeSales{}, drop},
		{"zero quantity", strings.Replace(validEvent, `"quantity": 2`, `"quantity": 0`, 1), &fakeSales{}, drop},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			consumer, _ := newTestConsumer(test.sales)
			got := consumer.process(context.Background(), []byte(test.data), 1)
			if got.action != test.want {
				t.Errorf("action = %v, want %v", got.action, test.want)
			}
			if got.action == drop && got.reason == "" {
				t.Error("a dropped message needs a reason")
			}
			if got.action == retry && got.delay <= 0 {
				t.Error("a retry needs a delay")
			}
		})
	}
}

// A message that can't be read never reaches the use case.
func TestProcessDoesNotApplyUnreadableMessages(t *testing.T) {
	sales := &fakeSales{}
	consumer, _ := newTestConsumer(sales)
	consumer.process(context.Background(), []byte(`not json`), 1)
	if sales.calls != 0 {
		t.Error("Apply was called")
	}
}

func TestProcessLogsTheSale(t *testing.T) {
	consumer, logs := newTestConsumer(&fakeSales{result: usecase.Applied})
	consumer.process(context.Background(), []byte(validEvent), 1)
	for _, want := range []string{`"msg":"sale applied"`, `"event_id":"0193f3c2-7777-7000-8000-000000000001"`, `"sale_id":"0193f3c2-6666`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log %s is missing %s", logs.String(), want)
		}
	}
}

func TestRetryDelayGrowsUpToAMinute(t *testing.T) {
	for delivered, want := range map[uint64]time.Duration{
		0: 2 * time.Second, 1: 2 * time.Second, 2: 4 * time.Second, 3: 8 * time.Second,
		6: time.Minute, 100: time.Minute,
	} {
		if got := retryDelay(delivered); got != want {
			t.Errorf("retryDelay(%d) = %v, want %v", delivered, got, want)
		}
	}
}
