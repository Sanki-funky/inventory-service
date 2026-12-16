package usecase

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
)

// Catalog looks up recipes in catalog-service. An interface, so the consumer
// doesn't care whether it's REST or gRPC, and tests can use a fake.
type Catalog interface {
	// Recipe returns exactly this version of the product's recipe, for the
	// tenant in ctx.
	//
	// It returns ErrRecipeNotFound when catalog doesn't have that version,
	// and an error wrapping ErrCatalogUnavailable when catalog can't be asked.
	Recipe(ctx context.Context, productID uuid.UUID, version int) (domain.Recipe, error)
}

var (
	// ErrRecipeNotFound means catalog answered 404: the tenant has no such
	// product, or the product has no such recipe version. Versions never
	// change, so asking again won't help: the sale can't be deducted, and the
	// consumer logs it and drops the message instead of retrying forever.
	ErrRecipeNotFound = errors.New("recipe not found")

	// ErrCatalogUnavailable means catalog couldn't be asked: it's down, too
	// slow (over CATALOG_TIMEOUT), answered 5xx, or sent a response we can't
	// read. It's temporary, so the consumer retries the sale later.
	ErrCatalogUnavailable = errors.New("the catalog is unavailable")
)
