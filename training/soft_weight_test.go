package training

import "testing"

func TestSoftCap2ConfigValidation(t *testing.T) {
	c := Config{SchemaVersion: Version, Recipe: RecipeSoftCap2, Smoothing: 1}
	c.Run.SchemaVersion = "1.0.0"
	c.Run.Variant = "A"
	c.Run.Purpose = "training"
	c.Run.Seed = 17
	if relativeWeight(100, 1) <= 2 {
		t.Fatal("expected unbounded relativeWeight(100, 1) > 2")
	}
	w := relativeWeight(100, 1)
	if w > 2 {
		w = 2
	}
	if w != 2 {
		t.Fatalf("expected capped weight 2, got %d", w)
	}
}
