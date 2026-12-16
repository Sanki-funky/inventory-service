package domain

import (
	"maps"
	"testing"

	"github.com/google/uuid"
)

func TestRecipeUsage(t *testing.T) {
	latte := Recipe{
		ProductID: uuid.New(),
		Version:   1,
		Lines:     []RecipeLine{{coffee, 18}, {milk, 200}},
	}
	got := latte.Usage(2)
	want := map[uuid.UUID]int64{coffee: 36, milk: 400}
	if !maps.Equal(got, want) {
		t.Errorf("Usage(2) = %v, want %v", got, want)
	}
}

func TestRecipeUsageAddsRepeatedIngredients(t *testing.T) {
	doubleShot := Recipe{Lines: []RecipeLine{{coffee, 18}, {coffee, 18}}}
	got := doubleShot.Usage(3)
	want := map[uuid.UUID]int64{coffee: 108}
	if !maps.Equal(got, want) {
		t.Errorf("Usage(3) = %v, want %v", got, want)
	}
}

func TestRecipeUsageOfEmptyRecipe(t *testing.T) {
	if got := (Recipe{}).Usage(5); len(got) != 0 {
		t.Errorf("Usage(5) = %v, want empty", got)
	}
}
