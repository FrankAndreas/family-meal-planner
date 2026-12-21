// Package useup is "Was habe ich?": how a recipe fits what someone has at home (spec 2026-11-01), for the family's
// collection and for Swissmilk's (use_up.py).
package useup

import (
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pantry"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// MaxMissing: "Jetzt kochen" doesn't show recipes missing more than this.
const MaxMissing = 2

// Ingredient is a (name, note) pair of a recipe.
type Ingredient struct{ Name, Note string }

func optional(note string) bool {
	note = pytext.SortKey(note)
	return strings.Contains(note, "belieben") || strings.Contains(note, "optional")
}

// Check says, for a recipe's ingredients, which typed words it uses, and what is missing (neither typed nor a basic nor
// optional), each thing once. Both lists are never nil.
func Check(ingredients []Ingredient, typed, staples []string) (used, missing []string) {
	used, missing = []string{}, []string{}
	for _, word := range typed {
		for _, i := range ingredients {
			if pantry.Matches(word, i.Name, false) {
				used = append(used, word)
				break
			}
		}
	}
	missingKeys := map[string]bool{}
	for _, i := range ingredients {
		if optional(i.Note) {
			continue
		}
		skip := false
		for _, word := range typed {
			if pantry.Matches(word, i.Name, false) {
				skip = true
				break
			}
		}
		if skip || pantry.Covered(i.Name, staples, true) {
			continue
		}
		// The same thing in two groups ("Butter" for dough and topping) is one thing to buy
		if key := pantry.Canonical(i.Name); !missingKeys[key] {
			missingKeys[key] = true
			missing = append(missing, i.Name)
		}
	}
	return used, missing
}

// Fit is how well a recipe fits, for sorting (smaller is better): Aufbrauchen by used first, Jetzt kochen by missing
// first.
func Fit(mode string, used, missing []string) (int, int) {
	if mode == "use_up" {
		return -len(used), len(missing)
	}
	return len(missing), -len(used)
}

// TypedWords are the typed words without blanks, one per synonym group (as first typed).
func TypedWords(have []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, h := range have {
		word := pytext.Strip(h)
		if word == "" {
			continue
		}
		if key := pantry.Canonical(word); !seen[key] {
			seen[key] = true
			result = append(result, word)
		}
	}
	return result
}
