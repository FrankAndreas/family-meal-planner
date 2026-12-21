// Package scaling scales a recipe to the number of people at the table, with amounts rounded the way people measure
// (scaling.py). Pure functions: the recipe view uses them, and the shopping list.
package scaling

import (
	"math"
	"strconv"
)

// counted: things counted, not weighed: half an egg is fine, a third isn't. "" is no unit.
var counted = map[string]bool{
	"": true, "piece": true, "clove": true, "slice": true, "bunch": true, "can": true, "cup": true, "pack": true,
	"handful": true,
}

// round is Python's round(x, digits) of a float: the exactly rounded decimal, ties to even.
func round(x float64, digits int) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', digits, 64), 64)
	return r
}

// nearest rounds half up (2.25 -> 2.5), and again against float noise (0.1 + 0.2).
func nearest(value, step float64) float64 {
	return round(math.Floor(value/step+0.5)*step, 4)
}

// RoundAmount rounds an amount the way people measure it. unit "" is none.
func RoundAmount(amount float64, unit string) float64 {
	switch {
	case unit == "g" || unit == "ml":
		step := 50.0
		switch {
		case amount < 10:
			step = 1
		case amount < 100:
			step = 5
		case amount < 1000:
			step = 10
		}
		return nearest(amount, step)
	case unit == "kg" || unit == "l":
		step := 0.1
		if amount < 1 {
			step = 0.05
		}
		return nearest(amount, step)
	case unit == "dl":
		return math.Max(nearest(amount, 0.5), 0.5)
	case unit == "tsp" || unit == "tbsp":
		step := 0.5
		if amount < 1 {
			step = 0.25
		}
		return math.Max(nearest(amount, step), 0.25)
	case unit == "pinch":
		return math.Max(nearest(amount, 1), 1)
	case counted[unit]:
		return math.Max(nearest(amount, 0.5), 0.5)
	}
	return amount
}

// Factor is how much of the recipe `people` need. A yield in other units ("1 Blech") is taken as meant for the family.
// otherUnit says the recipe has such a unit (servings_unit is not None).
func Factor(servings float64, otherUnit bool, people float64, familySize int64) float64 {
	if otherUnit {
		return people / float64(familySize)
	}
	return people / servings
}

// Scale is the amount for the factor; nil stays nil. At the recipe's own yield it shows what was written.
func Scale(amount *float64, unit string, factor float64) *float64 {
	if amount == nil {
		return nil
	}
	if factor == 1 {
		return amount
	}
	scaled := RoundAmount(*amount*factor, unit)
	return &scaled
}
