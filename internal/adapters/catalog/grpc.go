package catalog

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	catalogv1 "github.com/Sanki-funky/catalog-service/api/proto/catalog/v1"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

// tenantMetadataKey carries the tenant to catalog's gRPC API, like the
// X-Tenant-ID header does over REST.
const tenantMetadataKey = "x-tenant-id"

// GRPCClient asks catalog-service about recipes over gRPC, with the
// sank.catalog.v1 contract that catalog publishes.
type GRPCClient struct {
	conn    *grpc.ClientConn
	recipes catalogv1.RecipeServiceClient
	timeout time.Duration
}

// GRPCClient implements usecase.Catalog. The compiler checks this line.
var _ usecase.Catalog = (*GRPCClient)(nil)

// NewGRPCClient returns a client for catalog's gRPC API at addr, such as
// catalog:9080. It doesn't connect yet: gRPC connects on the first call and
// reconnects by itself, so inventory starts while catalog is down. timeout
// limits one recipe lookup. Close the client when done.
func NewGRPCClient(addr string, timeout time.Duration) (*GRPCClient, error) {
	// Plain text inside the cluster, like the REST calls. TLS between
	// services would come with a service mesh or Keycloak service tokens.
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("catalog gRPC client: %w", err)
	}
	return newGRPCClient(conn, timeout), nil
}

func newGRPCClient(conn *grpc.ClientConn, timeout time.Duration) *GRPCClient {
	return &GRPCClient{conn: conn, recipes: catalogv1.NewRecipeServiceClient(conn), timeout: timeout}
}

// Close closes the connection.
func (c *GRPCClient) Close() error {
	return c.conn.Close()
}

// Recipe calls RecipeService/GetRecipe for the tenant in ctx. It always names
// the version: a sale is deducted with the recipe it was sold with.
func (c *GRPCClient) Recipe(ctx context.Context, productID uuid.UUID, version int) (domain.Recipe, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return domain.Recipe{}, err
	}
	if version < 1 {
		return domain.Recipe{}, fmt.Errorf("catalog: recipe version %d of %s: versions start at 1", version, productID)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, tenantMetadataKey, tenantID.String())

	resp, err := c.recipes.GetRecipe(ctx, &catalogv1.GetRecipeRequest{
		ProductId: productID.String(),
		Version:   int32(version),
	})
	if err != nil {
		return domain.Recipe{}, fromStatus(err, productID, version)
	}
	return toRecipe(resp.GetRecipe(), productID, version)
}

// toRecipe turns catalog's message into a domain.Recipe and checks it the
// same way as the REST client does.
func toRecipe(message *catalogv1.Recipe, productID uuid.UUID, version int) (domain.Recipe, error) {
	recipe := domain.Recipe{Version: int(message.GetVersion()), Lines: make([]domain.RecipeLine, 0, len(message.GetLines()))}
	var err error
	if recipe.ProductID, err = uuid.Parse(message.GetProductId()); err != nil {
		return domain.Recipe{}, fmt.Errorf("%w: product_id %q: %w", usecase.ErrCatalogUnavailable, message.GetProductId(), err)
	}
	for _, line := range message.GetLines() {
		ingredientID, err := uuid.Parse(line.GetIngredientId())
		if err != nil {
			return domain.Recipe{}, fmt.Errorf("%w: ingredient_id %q: %w", usecase.ErrCatalogUnavailable, line.GetIngredientId(), err)
		}
		recipe.Lines = append(recipe.Lines, domain.RecipeLine{IngredientID: ingredientID, Quantity: line.GetQuantity()})
	}
	return checkRecipe(recipe, productID, version)
}

// fromStatus turns a gRPC error into the errors usecase.Catalog promises,
// the same way the REST client treats HTTP status codes.
func fromStatus(err error, productID uuid.UUID, version int) error {
	st := status.Convert(err)
	switch st.Code() {
	case codes.NotFound:
		return fmt.Errorf("%w: version %d of product %s", usecase.ErrRecipeNotFound, version, productID)
	case codes.Unavailable, codes.DeadlineExceeded, codes.Canceled, codes.ResourceExhausted,
		codes.Aborted, codes.Internal, codes.Unknown:
		// Catalog is down, slow or failing: the sale is tried again later.
		return fmt.Errorf("%w: GetRecipe: %s: %s", usecase.ErrCatalogUnavailable, st.Code(), st.Message())
	default:
		// Such as INVALID_ARGUMENT: inventory sent something catalog doesn't
		// accept, which is a bug in inventory.
		return fmt.Errorf("catalog: GetRecipe: %s: %s", st.Code(), st.Message())
	}
}
