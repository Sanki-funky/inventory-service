// Package catalog holds the clients for catalog-service: Client over REST
// and GRPCClient over gRPC. Both implement usecase.Catalog: for each product
// sold, inventory asks catalog for the recipe version the sale used, to know
// which ingredients to deduct. CATALOG_GRPC_ADDR picks gRPC.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/tenant"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

// tenantHeader carries the tenant to catalog. For a sale it's the tenantId
// of the sales.completed event. Once Keycloak is in place, inventory will
// use a service token instead.
const tenantHeader = "X-Tenant-ID"

// maxBodyBytes limits how much of a response the client reads. A recipe is
// far smaller; the limit protects inventory from a broken or hostile response.
const maxBodyBytes = 1 << 20

// Client asks catalog-service about recipes over HTTP.
type Client struct {
	baseURL string
	timeout time.Duration
	http    *http.Client
}

// Client implements usecase.Catalog. The compiler checks this line.
var _ usecase.Catalog = (*Client)(nil)

// NewClient returns a client for the catalog at baseURL, such as
// http://catalog:8080. timeout limits one recipe lookup.
func NewClient(baseURL string, timeout time.Duration) *Client {
	return &Client{baseURL: baseURL, timeout: timeout, http: &http.Client{}}
}

// recipeResponse is the part of catalog's GET /products/{id}/recipe answer
// inventory needs. Catalog sends more (ingredientName, unit, createdAt); the
// decoder ignores it, so a new field in catalog doesn't break inventory.
type recipeResponse struct {
	ProductID uuid.UUID `json:"productId"`
	Version   int       `json:"version"`
	Lines     []struct {
		IngredientID uuid.UUID `json:"ingredientId"`
		Quantity     int64     `json:"quantity"`
	} `json:"lines"`
}

// Recipe calls GET /products/{id}/recipe?version=N for the tenant in ctx.
// It always names the version: a sale is deducted with the recipe it was
// sold with, never whatever is latest now.
func (c *Client) Recipe(ctx context.Context, productID uuid.UUID, version int) (domain.Recipe, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return domain.Recipe{}, err
	}
	if version < 1 {
		return domain.Recipe{}, fmt.Errorf("catalog: recipe version %d of %s: versions start at 1", version, productID)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var body recipeResponse
	query := url.Values{"version": {strconv.Itoa(version)}}
	status, err := c.getJSON(ctx, tenantID, &body, query, "products", productID.String(), "recipe")
	switch {
	case err != nil:
		return domain.Recipe{}, err
	case status == http.StatusNotFound:
		return domain.Recipe{}, fmt.Errorf("%w: version %d of product %s", usecase.ErrRecipeNotFound, version, productID)
	case status != http.StatusOK:
		return domain.Recipe{}, unexpectedStatus("GET /products/{id}/recipe", status)
	}

	recipe := domain.Recipe{ProductID: body.ProductID, Version: body.Version, Lines: make([]domain.RecipeLine, 0, len(body.Lines))}
	for _, line := range body.Lines {
		recipe.Lines = append(recipe.Lines, domain.RecipeLine{IngredientID: line.IngredientID, Quantity: line.Quantity})
	}
	return checkRecipe(recipe, productID, version)
}

// checkRecipe returns the recipe if it's the one that was asked for and one
// inventory can deduct. Otherwise the error wraps ErrCatalogUnavailable: a
// wrong recipe would silently deduct the wrong stock, so it's not trusted.
func checkRecipe(recipe domain.Recipe, productID uuid.UUID, version int) (domain.Recipe, error) {
	err := func() error {
		switch {
		case recipe.ProductID != productID:
			return fmt.Errorf("asked for product %s, got %s", productID, recipe.ProductID)
		case recipe.Version != version:
			return fmt.Errorf("asked for recipe version %d of %s, got %d", version, productID, recipe.Version)
		case len(recipe.Lines) == 0:
			return fmt.Errorf("recipe version %d of %s has no lines", version, productID)
		}
		for i, line := range recipe.Lines {
			if line.IngredientID == uuid.Nil || line.Quantity < 1 {
				return fmt.Errorf("recipe version %d of %s: line %d has ingredient %s and quantity %d",
					version, productID, i, line.IngredientID, line.Quantity)
			}
		}
		return nil
	}()
	if err != nil {
		return domain.Recipe{}, fmt.Errorf("%w: %w", usecase.ErrCatalogUnavailable, err)
	}
	return recipe, nil
}

// getJSON sends GET baseURL/path...?query as the tenant and returns the
// status code. Only a 200 response is decoded into dst; for any other
// status the caller decides what it means.
//
// When catalog can't be reached at all (connection refused, DNS, timeout),
// or its 200 response isn't the JSON we expect, the error wraps
// usecase.ErrCatalogUnavailable.
func (c *Client) getJSON(ctx context.Context, tenantID uuid.UUID, dst any, query url.Values, path ...string) (int, error) {
	// JoinPath handles the slashes, so CATALOG_URL may end with / or not.
	// It only builds the path; the query string is set separately.
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return 0, fmt.Errorf("catalog URL: %w", err)
	}
	u = u.JoinPath(path...)
	u.RawQuery = query.Encode()

	// WithContext: when the context is cancelled or the timeout passes, this
	// call stops too.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, fmt.Errorf("catalog request: %w", err)
	}
	req.Header.Set(tenantHeader, tenantID.String())
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", usecase.ErrCatalogUnavailable, err)
	}
	// Always close the body, or the connection is never reused and inventory
	// eventually runs out of them.
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Read the rest, so the connection can be reused for the next call.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(dst); err != nil {
		return 0, fmt.Errorf("%w: decode GET %s: %w", usecase.ErrCatalogUnavailable, u.Path, err)
	}
	return resp.StatusCode, nil
}

// unexpectedStatus is the error for a status the client doesn't expect.
// 5xx means catalog has a problem, so the sale is retried later. Anything
// else (such as 400) means inventory sent something catalog doesn't accept,
// which is a bug in inventory.
func unexpectedStatus(call string, status int) error {
	if status >= 500 {
		return fmt.Errorf("%w: %s answered %d", usecase.ErrCatalogUnavailable, call, status)
	}
	return errors.New("catalog: " + call + " answered " + strconv.Itoa(status))
}
