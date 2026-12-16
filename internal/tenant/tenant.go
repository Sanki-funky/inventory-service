// Package tenant carries the current request's tenant in its context.
//
// A tenant is one customer company using Šank. The HTTP middleware works out
// the tenant of each request and stores it with WithID. Handlers and use
// cases only ever read it with FromContext, never from headers or request
// bodies, so changing how the tenant is found (a header now, the Keycloak
// token later) only changes the middleware.
package tenant

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// ErrMissing means the context has no tenant. The middleware rejects such
// requests, so reaching a use case without one is a bug.
var ErrMissing = errors.New("no tenant in the request context")

type contextKey struct{}

// WithID returns a copy of ctx that carries the tenant id.
func WithID(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// FromContext returns the tenant stored by WithID.
func FromContext(ctx context.Context) (uuid.UUID, error) {
	id, ok := ctx.Value(contextKey{}).(uuid.UUID)
	if !ok || id == uuid.Nil {
		return uuid.Nil, ErrMissing
	}
	return id, nil
}
