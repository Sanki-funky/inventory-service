package catalog

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	catalogv1 "github.com/Sanki-funky/catalog-service/api/proto/catalog/v1"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

// fakeRecipeService is a small catalog RecipeService: the cappuccino has
// versions 1 (150 ml milk) and 2 (200 ml milk). Like the real one, it
// answers INVALID_ARGUMENT without a tenant.
type fakeRecipeService struct {
	catalogv1.UnimplementedRecipeServiceServer

	mu       sync.Mutex
	requests []*catalogv1.GetRecipeRequest

	code     codes.Code        // when set, every call fails with it
	response *catalogv1.Recipe // when set, every call answers it
	delay    time.Duration
}

func (f *fakeRecipeService) GetRecipe(ctx context.Context, req *catalogv1.GetRecipeRequest) (*catalogv1.GetRecipeResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if values := md.Get("x-tenant-id"); len(values) != 1 || values[0] != tenantA.String() {
		return nil, status.Error(codes.InvalidArgument, "the x-tenant-id metadata is required")
	}
	switch {
	case f.code != codes.OK:
		return nil, status.Error(f.code, "failing on purpose")
	case f.response != nil:
		return &catalogv1.GetRecipeResponse{Recipe: f.response}, nil
	}
	milkPerCup := map[int32]int64{1: 150, 2: 200}[req.GetVersion()]
	if req.GetProductId() != cappuccino.String() || milkPerCup == 0 {
		return nil, status.Error(codes.NotFound, "recipe not found")
	}
	return &catalogv1.GetRecipeResponse{Recipe: &catalogv1.Recipe{
		Id:        "0193f3c2-4444-7000-8000-000000000001",
		ProductId: cappuccino.String(),
		Version:   req.GetVersion(),
		Lines: []*catalogv1.RecipeLine{
			{IngredientId: coffee.String(), IngredientName: "Coffee beans", Unit: "g", Quantity: 18},
			{IngredientId: milk.String(), IngredientName: "Milk", Unit: "ml", Quantity: milkPerCup},
		},
	}}, nil
}

// startGRPC serves fake on an in-memory connection and returns a client for
// it, so the test goes through real gRPC encoding and status codes.
func startGRPC(t *testing.T, fake *fakeRecipeService, timeout time.Duration) *GRPCClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	catalogv1.RegisterRecipeServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	client := newGRPCClient(conn, timeout)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestGRPCRecipeReturnsTheAskedVersion(t *testing.T) {
	fake := &fakeRecipeService{}
	client := startGRPC(t, fake, time.Second)

	for version, wantMilk := range map[int]int64{1: 150, 2: 200} {
		got, err := client.Recipe(asTenant(), cappuccino, version)
		if err != nil {
			t.Fatalf("version %d: %v", version, err)
		}
		want := []domain.RecipeLine{{IngredientID: coffee, Quantity: 18}, {IngredientID: milk, Quantity: wantMilk}}
		if got.ProductID != cappuccino || got.Version != version || len(got.Lines) != 2 || got.Lines[0] != want[0] || got.Lines[1] != want[1] {
			t.Errorf("version %d: got %+v, want lines %+v", version, got, want)
		}
	}
	// Each request named the product and the version explicitly.
	for _, req := range fake.requests {
		if req.GetProductId() != cappuccino.String() || req.GetVersion() < 1 {
			t.Errorf("request %v", req)
		}
	}
}

func TestGRPCRecipeNotFound(t *testing.T) {
	client := startGRPC(t, &fakeRecipeService{}, time.Second)
	_, err := client.Recipe(asTenant(), cappuccino, 9)
	if !errors.Is(err, usecase.ErrRecipeNotFound) || errors.Is(err, usecase.ErrCatalogUnavailable) {
		t.Errorf("unknown version: err = %v, want only ErrRecipeNotFound", err)
	}
	if _, err := client.Recipe(asTenant(), unknown, 1); !errors.Is(err, usecase.ErrRecipeNotFound) {
		t.Errorf("unknown product: err = %v, want ErrRecipeNotFound", err)
	}
}

func TestGRPCRecipeWhenCatalogFails(t *testing.T) {
	tests := []struct {
		name            string
		fake            *fakeRecipeService
		wantUnavailable bool
	}{
		{"unavailable", &fakeRecipeService{code: codes.Unavailable}, true},
		{"internal", &fakeRecipeService{code: codes.Internal}, true},
		{"other version", &fakeRecipeService{response: &catalogv1.Recipe{ProductId: cappuccino.String(), Version: 2,
			Lines: []*catalogv1.RecipeLine{{IngredientId: coffee.String(), Quantity: 18}}}}, true},
		{"no lines", &fakeRecipeService{response: &catalogv1.Recipe{ProductId: cappuccino.String(), Version: 1}}, true},
		{"bad ingredient id", &fakeRecipeService{response: &catalogv1.Recipe{ProductId: cappuccino.String(), Version: 1,
			Lines: []*catalogv1.RecipeLine{{IngredientId: "coffee", Quantity: 18}}}}, true},
		// INVALID_ARGUMENT means inventory sent a bad request: a bug, not an outage.
		{"invalid argument", &fakeRecipeService{code: codes.InvalidArgument}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := startGRPC(t, test.fake, time.Second).Recipe(asTenant(), cappuccino, 1)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := errors.Is(err, usecase.ErrCatalogUnavailable); got != test.wantUnavailable {
				t.Errorf("errors.Is(ErrCatalogUnavailable) = %v, want %v; err = %v", got, test.wantUnavailable, err)
			}
		})
	}
}

func TestGRPCRecipeGivesUpAfterTheTimeout(t *testing.T) {
	client := startGRPC(t, &fakeRecipeService{delay: 5 * time.Second}, 50*time.Millisecond)
	started := time.Now()
	_, err := client.Recipe(asTenant(), cappuccino, 1)
	if !errors.Is(err, usecase.ErrCatalogUnavailable) {
		t.Errorf("err = %v, want ErrCatalogUnavailable", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("took %v, want about the 50ms timeout", elapsed)
	}
}

func TestGRPCRecipeWhenCatalogIsDown(t *testing.T) {
	// Nothing listens on port 1, so the connection fails right away.
	client, err := NewGRPCClient("127.0.0.1:1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Recipe(asTenant(), cappuccino, 1); !errors.Is(err, usecase.ErrCatalogUnavailable) {
		t.Errorf("err = %v, want ErrCatalogUnavailable", err)
	}
}

func TestGRPCRecipeNeedsATenantAndAVersion(t *testing.T) {
	fake := &fakeRecipeService{}
	client := startGRPC(t, fake, time.Second)
	if _, err := client.Recipe(context.Background(), cappuccino, 1); !errors.Is(err, tenant.ErrMissing) {
		t.Errorf("err = %v, want tenant.ErrMissing", err)
	}
	if _, err := client.Recipe(asTenant(), cappuccino, 0); err == nil {
		t.Error("version 0: expected an error")
	}
	if len(fake.requests) != 0 {
		t.Error("asked catalog anyway")
	}
}
