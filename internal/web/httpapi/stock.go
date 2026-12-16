package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

// stockHandlers maps HTTP requests to the stock use cases. The request and
// response shapes are documented in api/openapi.yaml.
type stockHandlers struct {
	stock  *usecase.Stock
	logger *slog.Logger
}

type stockLevelResponse struct {
	IngredientID uuid.UUID `json:"ingredientId"`
	Quantity     int64     `json:"quantity"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type stockListResponse struct {
	LocationID uuid.UUID            `json:"locationId"`
	Items      []stockLevelResponse `json:"items"`
}

// list handles GET /stock?locationId=...
func (h stockHandlers) list(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("locationId")
	if raw == "" {
		writeProblem(w, http.StatusBadRequest, "the locationId query parameter is required")
		return
	}
	locationID, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		writeProblem(w, http.StatusBadRequest, "the locationId query parameter must be a UUID")
		return
	}
	levels, err := h.stock.List(r.Context(), locationID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	// An object rather than a bare array, so fields such as a page cursor
	// can be added later without breaking clients.
	response := stockListResponse{LocationID: locationID, Items: make([]stockLevelResponse, 0, len(levels))}
	for _, level := range levels {
		response.Items = append(response.Items, stockLevelResponse{
			IngredientID: level.IngredientID,
			Quantity:     level.Quantity,
			UpdatedAt:    level.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, response)
}

type countRequest struct {
	LocationID uuid.UUID `json:"locationId"`
	Lines      []struct {
		IngredientID uuid.UUID `json:"ingredientId"`
		Quantity     int64     `json:"quantity"`
	} `json:"lines"`
}

type countedLineResponse struct {
	IngredientID uuid.UUID `json:"ingredientId"`
	Quantity     int64     `json:"quantity"`
	Difference   int64     `json:"difference"`
}

type countResponse struct {
	LocationID uuid.UUID             `json:"locationId"`
	CountedAt  time.Time             `json:"countedAt"`
	Lines      []countedLineResponse `json:"lines"`
}

// count handles POST /stock/counts.
func (h stockHandlers) count(w http.ResponseWriter, r *http.Request) {
	var body countRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeProblem(w, http.StatusBadRequest, err.Error())
		return
	}
	input := usecase.CountInput{LocationID: body.LocationID, Lines: make([]domain.CountLine, 0, len(body.Lines))}
	for _, line := range body.Lines {
		input.Lines = append(input.Lines, domain.CountLine{IngredientID: line.IngredientID, Quantity: line.Quantity})
	}
	result, err := h.stock.Count(r.Context(), input)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response := countResponse{
		LocationID: result.LocationID,
		CountedAt:  result.CountedAt,
		Lines:      make([]countedLineResponse, 0, len(result.Lines)),
	}
	for _, line := range result.Lines {
		response.Lines = append(response.Lines, countedLineResponse{
			IngredientID: line.IngredientID,
			Quantity:     line.Quantity,
			Difference:   line.Difference,
		})
	}
	writeJSON(w, http.StatusCreated, response)
}

// writeError turns a use case error into a response. Expected errors get a
// helpful message. Anything else is a bug or an outage: it's logged, and the
// client only gets a generic message, so no internals leak.
func (h stockHandlers) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *domain.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeProblem(w, http.StatusUnprocessableEntity, invalid.Error())
	default:
		h.logger.ErrorContext(r.Context(), "request failed",
			slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("error", err))
		writeProblem(w, http.StatusInternalServerError, "something went wrong; try again later")
	}
}
