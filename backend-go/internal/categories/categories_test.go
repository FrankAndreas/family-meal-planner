package categories_test

// tests/test_categories.py.

import (
	"slices"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
)

var listed = map[string][]string{
	"main":      {"Hauptgericht", "Hauptspeise", "Hauptgang", "Main course", "Main dish", "Plat principal"},
	"dessert":   {"Dessert", "Nachspeise", "Nachtisch", "Süssspeise"},
	"apero":     {"Apéro", "Apero", "Fingerfood", "Appetizer", "Häppchen"},
	"starter":   {"Vorspeise", "Starter", "Entrée"},
	"soup":      {"Suppe", "Soup", "Soupe"},
	"salad":     {"Salat", "Salad", "Salade"},
	"side":      {"Beilage", "Side dish", "Accompagnement"},
	"breakfast": {"Frühstück", "Zmorge", "Brunch", "Breakfast"},
	"baking":    {"Gebäck", "Kuchen", "Backen", "Brot", "Guetzli", "Torte", "Cake", "Baking"},
	"snack":     {"Snack", "Zvieri", "Znüni", "Imbiss"},
}

func want(t *testing.T, values []string, found, rest []string) {
	t.Helper()
	gotFound, gotRest := categories.FromWords(values)
	if !slices.Equal(gotFound, found) || !slices.Equal(gotRest, rest) {
		t.Errorf("FromWords(%q) = %v, %v; want %v, %v", values, gotFound, gotRest, found, rest)
	}
}

func TestKeysInOrder(t *testing.T) {
	want := []string{"breakfast", "apero", "starter", "soup", "salad", "main", "side", "dessert", "baking", "snack"}
	if !slices.Equal(categories.All, want) {
		t.Fatalf("All = %v", categories.All)
	}
}

func TestEveryListedWordMaps(t *testing.T) {
	for category, words := range listed {
		for _, word := range words {
			want(t, []string{word}, []string{category}, []string{})
		}
	}
}

func TestCaseAndAccentsDontMatter(t *testing.T) {
	want(t, []string{"apero"}, []string{"apero"}, []string{})
	want(t, []string{"ZMORGE"}, []string{"breakfast"}, []string{})
	want(t, []string{"Frühstuck"}, []string{"breakfast"}, []string{})
}

func TestNoSubstringMatches(t *testing.T) {
	for _, value := range []string{"Salatsauce", "Suppengrün", "Kuchenblech", "Brotaufstrich"} {
		want(t, []string{value}, []string{}, []string{value})
	}
}

func TestWholeWordInsideAPhrase(t *testing.T) {
	want(t, []string{"Kuchen & Torten"}, []string{"baking"}, []string{})
	want(t, []string{"Schnelle Suppe"}, []string{"soup"}, []string{})
}

func TestLeftoversKeepSpellingAndOrder(t *testing.T) {
	want(t, []string{"Vegetarisch", "Hauptgericht", "schnell", "Dessert"},
		[]string{"main", "dessert"}, []string{"Vegetarisch", "schnell"})
}

func TestAllValuesCategories(t *testing.T) {
	want(t, []string{"Hauptgericht", "Dessert"}, []string{"main", "dessert"}, []string{})
}

func TestClean(t *testing.T) {
	got := categories.Clean([]any{"snack", "main", "nope", "main", 3})
	if !slices.Equal(got, []string{"main", "snack"}) {
		t.Fatalf("Clean = %v", got)
	}
}

func TestSlotGroup(t *testing.T) {
	for _, c := range []struct {
		categories []string
		slot       string
		group      int
	}{
		{[]string{"main"}, "dinner", 0}, {[]string{"main", "apero"}, "snack", 0}, {nil, "dinner", 1},
		{[]string{"dessert"}, "dinner", 1}, {[]string{"side", "dessert"}, "lunch", 1}, {[]string{"baking"}, "dinner", 2},
		{[]string{"baking", "dessert"}, "dinner", 2}, {[]string{"breakfast"}, "breakfast", 0},
		{[]string{"gone"}, "dinner", 1},
	} {
		if got := categories.SlotGroup(c.categories, c.slot); got != c.group {
			t.Errorf("SlotGroup(%v, %s) = %d, want %d", c.categories, c.slot, got, c.group)
		}
	}
}
