package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/tenant"
)

// TenantHeader carries the tenant until Keycloak is in place.
const TenantHeader = "X-Tenant-ID"

// requireTenant works out the request's tenant and puts it into the request
// context for the handlers and use cases. Requests without a valid tenant
// get 400 and never reach next.
//
// For now the tenant comes from the X-Tenant-ID header, which anyone can set.
// Once Keycloak is in place, only this function changes: it will read the
// tenant from the verified token instead.
func requireTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.Header.Get(TenantHeader)
		if raw == "" {
			writeProblem(w, http.StatusBadRequest, "the "+TenantHeader+" header is required")
			return
		}
		// uuid.Parse also accepts forms such as "urn:uuid:..." and braces;
		// only accept the usual 36-character form.
		id, err := uuid.Parse(raw)
		if err != nil || len(raw) != 36 || id == uuid.Nil {
			writeProblem(w, http.StatusBadRequest, "the "+TenantHeader+" header must be a UUID")
			return
		}
		next.ServeHTTP(w, r.WithContext(tenant.WithID(r.Context(), id)))
	})
}
