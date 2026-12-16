package domain

import "github.com/google/uuid"

// RecipeLine is how much of one ingredient one product uses.
type RecipeLine struct {
	IngredientID uuid.UUID
	// Quantity is per one product, in the ingredient's unit (g, ml or pcs).
	Quantity int64
}

// Recipe is one version of a product's recipe, as catalog-service returns
// it. Versions never change: editing a recipe in catalog adds a new version,
// so a sale is always deducted with the recipe that applied when it happened.
type Recipe struct {
	ProductID uuid.UUID
	Version   int
	Lines     []RecipeLine
}

// Usage returns how much of each ingredient `quantity` products use.
// Lines that name the same ingredient are added together, so each
// ingredient appears once.
//
// quantity must be 1 or more; the caller checks it when it reads the sale.
func (r Recipe) Usage(quantity int) map[uuid.UUID]int64 {
	usage := make(map[uuid.UUID]int64, len(r.Lines))
	for _, line := range r.Lines {
		usage[line.IngredientID] += line.Quantity * int64(quantity)
	}
	return usage
}
