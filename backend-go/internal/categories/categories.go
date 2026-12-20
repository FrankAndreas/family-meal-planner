// Package categories has the recipe categories (spec 2026-11-05): a fixed list, which of them fit a slot of the day, and
// the words on websites and in tags that name them (categories.py). The text shown for a key comes from the frontend's
// locales.
package categories

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// All is the order everywhere they're listed; frontend/src/categories.ts mirrors it.
var All = []string{"breakfast", "apero", "starter", "soup", "salad", "main", "side", "dessert", "baking", "snack"}

// slotFits is what comes first in the suggestions when planning that slot.
var slotFits = map[string][]string{
	"breakfast": {"breakfast", "baking"},
	"snack":     {"snack", "baking", "apero"},
	"lunch":     {"main", "soup", "salad", "starter"},
	"dinner":    {"main", "soup", "salad", "starter"},
}

// neutral is usually planned next to a main dish: neither up nor down.
var neutral = []string{"side", "dessert"}

// words are the words on websites and in tags that name a category.
var words = map[string][]string{
	"breakfast": {"Frühstück", "Zmorge", "Brunch", "Breakfast"},
	"apero":     {"Apéro", "Apéros", "Apero", "Aperitif", "Fingerfood", "Appetizer", "Appetizers", "Häppchen"},
	"starter":   {"Vorspeise", "Vorspeisen", "Starter", "Starters", "Entrée", "Entrées"},
	"soup":      {"Suppe", "Suppen", "Soup", "Soups", "Soupe", "Soupes"},
	"salad":     {"Salat", "Salate", "Salad", "Salads", "Salade", "Salades"},
	"main": {
		"Hauptgericht", "Hauptgerichte", "Hauptspeise", "Hauptspeisen", "Hauptgang", "Main course", "Main courses",
		"Main dish", "Main dishes", "Plat principal", "Plats principaux",
	},
	"side":    {"Beilage", "Beilagen", "Side dish", "Side dishes", "Accompagnement", "Accompagnements"},
	"dessert": {"Dessert", "Desserts", "Nachspeise", "Nachspeisen", "Nachtisch", "Süssspeise", "Süssspeisen"},
	"baking": {
		"Gebäck", "Kuchen", "Backen", "Brot", "Brote", "Guetzli", "Torte", "Torten", "Cake", "Cakes", "Baking",
	},
	"snack": {"Snack", "Snacks", "Zvieri", "Znüni", "Imbiss"},
}

// keys are the words' sort keys, per category.
var keys = func() map[string][]string {
	out := map[string][]string{}
	for category, list := range words {
		for _, w := range list {
			out[category] = append(out[category], pytext.SortKey(w))
		}
	}
	return out
}()

// Known says whether key is one of All.
func Known(key string) bool { return contains(All, key) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Clean is clean(): the known keys only, each once, in All's order. Values that are no strings are dropped.
func Clean[T any](values []T) []string {
	given := map[string]bool{}
	for _, v := range values {
		if s, ok := any(v).(string); ok {
			given[s] = true
		}
	}
	out := []string{}
	for _, c := range All {
		if given[c] {
			out = append(out, c)
		}
	}
	return out
}

// isWord is Python's \w: a letter, a digit or an underscore.
func isWord(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

// named says whether the key has the word as a whole word, as (?<!\w)word(?!\w).
func named(key, word string) bool {
	for from := 0; from <= len(key)-len(word); {
		i := strings.Index(key[from:], word)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(word)
		before, _ := utf8.DecodeLastRuneInString(key[:start])
		after, _ := utf8.DecodeRuneInString(key[end:])
		if (start == 0 || !isWord(before)) && (end == len(key) || !isWord(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(key[start:])
		from = start + size
	}
	return false
}

// FromWords is from_words: the categories the values name (whole words, case and accents ignored), and the values
// that named none, as they were. A value is not split further: callers split on commas.
func FromWords(values []string) (found, rest []string) {
	hit := map[string]bool{}
	rest = []string{}
	for _, value := range values {
		key := pytext.SortKey(value)
		matched := false
		for category, list := range keys {
			for _, w := range list {
				if named(key, w) {
					hit[category], matched = true, true
					break
				}
			}
		}
		if !matched {
			rest = append(rest, value)
		}
	}
	found = []string{}
	for _, c := range All {
		if hit[c] {
			found = append(found, c)
		}
	}
	return found, rest
}

// SlotGroup is slot_group: 0 fits the slot; 1 unknown (no categories, or only side dish / dessert); 2 fits another
// slot.
func SlotGroup(values []string, slot string) int {
	known := Clean(values)
	for _, c := range known {
		if contains(slotFits[slot], c) {
			return 0
		}
	}
	for _, c := range known {
		if !contains(neutral, c) {
			return 2
		}
	}
	return 1
}
