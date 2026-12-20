package scaling_test

// tests/test_scaling.py, the functions' half.

import (
	"math"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/scaling"
)

func TestRoundAmount(t *testing.T) {
	for _, c := range []struct {
		amount   float64
		unit     string
		expected float64
	}{
		{347.5, "g", 350}, {7.4, "g", 7}, {42, "ml", 40}, {1234, "g", 1250}, {0.47, "kg", 0.45}, {1.23, "l", 1.2},
		{0.3, "dl", 0.5}, {1.3, "dl", 1.5}, {0.1, "tsp", 0.25}, {0.6, "tbsp", 0.5}, {1.3, "tbsp", 1.5},
		{0.4, "pinch", 1}, {0.5, "", 0.5}, {0.2, "piece", 0.5}, {2.25, "clove", 2.5}, {1.74, "can", 1.5},
	} {
		if got := scaling.RoundAmount(c.amount, c.unit); math.Abs(got-c.expected) > 1e-6 {
			t.Errorf("RoundAmount(%v, %q) = %v, want %v", c.amount, c.unit, got, c.expected)
		}
	}
}

func TestFactorPeople(t *testing.T) {
	if got := scaling.Factor(4, false, 2, 4); got != 0.5 {
		t.Fatalf("factor = %v", got)
	}
}

func TestFactorOtherYieldUsesFamilySize(t *testing.T) {
	if got := scaling.Factor(1, true, 2, 4); got != 0.5 {
		t.Fatalf("factor = %v", got)
	}
}

func TestScaleKeepsMissingAmount(t *testing.T) {
	if got := scaling.Scale(nil, "", 0.5); got != nil {
		t.Fatalf("scale = %v", *got)
	}
}

func TestScaleUnchangedAtFactorOne(t *testing.T) {
	amount := 347.5
	if got := scaling.Scale(&amount, "g", 1); *got != 347.5 {
		t.Fatalf("scale = %v", *got)
	}
}

func TestScaleRounds(t *testing.T) {
	three, one := 3.0, 1.0
	if got := scaling.Scale(&three, "piece", 0.5); *got != 1.5 {
		t.Errorf("scale = %v", *got)
	}
	if got := scaling.Scale(&one, "", 1.0/3); *got != 0.5 {
		t.Errorf("scale = %v", *got)
	}
}
