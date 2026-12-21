package pantry_test

// tests/test_pantry.py: the same tables, the same assertions.

import (
	"reflect"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pantry"
)

type pair struct{ typed, ingredient string }

var match = []pair{
	{"Kartoffeln", "Kartoffel"}, {"Kartoffeln", "festkochende Kartoffeln"}, {"Kartoffeln", "Kartoffeln (mehlig)"},
	{"Kartoffeln", "kartoffeln, festkochend"},
	{"Tomate", "Tomaten"}, {"Tomate", "Cherrytomaten"}, {"Tomate", "gehackte Tomaten (Dose)"}, {"Tomaten", "Tomate"},
	{"Lauch", "Lauch"}, {"Lauch", "Lauchstange"},
	{"Rahm", "Rahm"}, {"Rahm", "Vollrahm"}, {"Rahm", "Halbrahm"}, {"Rahm", "saurer Halbrahm"},
	{"Ei", "Ei"}, {"Ei", "Eier"}, {"Milch", "Milch"}, {"Milch", "Vollmilch"},
	{"Zwiebel", "rote Zwiebeln"}, {"Butter", "Kochbutter"},
	{"Härdöpfel", "Kartoffeln"}, {"Sahne", "Rahm"}, {"Rüebli", "Karotten"}, {"zucchetti", "Zucchini"},
	{"ALPLER", "Älpler-Käse"},
	{"Nuss", "Nüsse"}, {"Nüsse", "Nuss"}, {"Haselnuss", "Haselnüsse"}, {"Mais", "Maiskörner"}, {"Reis", "Risottoreis"},
	{"crème fraîche", "Crème fraîche"}, {"Lauch, in Ringen", "Lauch"},
}

var noMatch = []pair{
	{"Ei", "Reis"}, {"Ei", "Eisbergsalat"}, {"Ei", "Weizen"}, {"Ei", "Hirsebrei"}, {"Ei", "Griessbrei"}, {"Ei", "Salbei"},
	{"Lauch", "Knoblauch"}, {"Lauch", "Schnittlauch"}, {"Lauch", "Bärlauch"}, {"Lauch", "Knoblauchzehe"},
	{"Kartoffel", "Süsskartoffel"}, {"Zwiebel", "Frühlingszwiebeln"}, {"Milch", "Kokosmilch"},
	{"Butter", "Erdnussbutter"}, {"Mehl", "Kartoffeln (mehlig)"}, {"Mehl", "mehligkochende Kartoffeln"},
	// Final review 2026-11-01: rice is not egg, and look-alikes that are a different food
	{"Ei", "Basmatireis"}, {"Ei", "Risottoreis"}, {"Ei", "Milchreis"}, {"Eier", "Risottoreis"}, {"Ei", "Haferkleie"},
	{"Butter", "Buttermilch"}, {"Milch", "Buttermilch"}, {"Milch", "Mandelmilch"}, {"Milch", "Hafermilch"},
	{"Zwiebel", "Lauchzwiebeln"}, {"Reis", "Hirsebrei"}, {"Reis", "Kartoffelbrei"}, {"Nuss", "Muskatnuss"},
	{"Apfel", "Granatapfel"}, {"Apfel", "Erdäpfel"}, {"Paprika", "Peperoncini"}, {"Zitrone", "Zitronengras"},
	{"Kohl", "Kohlrabi"}, {"Peperoni", "Paprika"}, {"Paprika", "Peperoni"},
	{"Crème fraîche", "Crème double"}, {"Crème fraîche", "Vanillecreme"},
	// Describing words, also capitalized at the start or in an all-lowercase name
	{"Mehl", "Mehligkochende Kartoffeln"}, {"Mehl", "kartoffeln, mehlig"},
}

var strictMatch = []pair{
	{"Öl", "Olivenöl"}, {"Salz", "Meersalz"}, {"Bouillon", "Gemüsebouillon"}, {"Pfeffer", "Pfeffer"},
	{"Salz", "Salz und Pfeffer"},
}

var strictNoMatch = []pair{
	{"Öl", "Karfiol"},
	{"Zucker", "Zuckerschoten"}, {"Zucker", "Zuckermais"}, {"Wasser", "Wassermelone"},
	{"Pfeffer", "Pfefferminze"}, {"Salz", "Salzkartoffeln"}, {"Mehl", "Kartoffeln (mehlig)"},
}

func TestMatches(t *testing.T) {
	for _, p := range match {
		if !pantry.Matches(p.typed, p.ingredient, false) {
			t.Errorf("%q should match %q", p.typed, p.ingredient)
		}
	}
}

func TestDoesNotMatch(t *testing.T) {
	for _, p := range noMatch {
		if pantry.Matches(p.typed, p.ingredient, false) {
			t.Errorf("%q should not match %q", p.typed, p.ingredient)
		}
	}
}

func TestBasicsMatch(t *testing.T) {
	for _, p := range strictMatch {
		if !pantry.Matches(p.typed, p.ingredient, true) {
			t.Errorf("%q should match %q strictly", p.typed, p.ingredient)
		}
	}
}

func TestBasicsDontMatchTheStartOfAWord(t *testing.T) {
	for _, p := range strictNoMatch {
		if pantry.Matches(p.typed, p.ingredient, true) {
			t.Errorf("%q should not match %q strictly", p.typed, p.ingredient)
		}
	}
}

func TestCanonical(t *testing.T) {
	c := pantry.Canonical
	if !(c("Rahm") == c("Sahne") && c("Sahne") == c("Rahms")) {
		t.Error("Rahm, Sahne, Rahms")
	}
	if c("Tomate") != c("Tomaten") {
		t.Error("Tomate")
	}
	if c("Ei") == c("Reis") {
		t.Error("Ei, Reis")
	}
	if c("Nuss") != c("Nüsse") {
		t.Error("Nuss")
	}
	if c("Peperoni") == c("Paprika") {
		t.Error("Peperoni")
	}
}

func TestDefaultStaples(t *testing.T) {
	want := []string{"Salz", "Pfeffer", "Öl", "Wasser", "Zucker", "Mehl", "Bouillon"}
	if !reflect.DeepEqual(pantry.DefaultStaples, want) {
		t.Errorf("%v", pantry.DefaultStaples)
	}
}

func TestTypedTextIsReadLikeAnIngredientName(t *testing.T) {
	for _, p := range []pair{{"Crème fraîche", "Crème fraîche"}, {"Kartoffeln!", "Kartoffeln"}, {"rote Zwiebeln", "rote Zwiebeln"}, {"Gewuerz12x", "Gewuerz12x"}} {
		if !pantry.Matches(p.typed, p.ingredient, false) || !pantry.Matches(p.typed, p.ingredient, true) {
			t.Errorf("%q and %q", p.typed, p.ingredient)
		}
	}
}

var covered = []string{
	"Salz und Pfeffer", "salz und pfeffer", "Salz, Pfeffer", "Olivenöl", "Pfeffer aus der Mühle", "Öl zum Braten",
	"Öl für die Pfanne", "Mehl zum Bestäuben", "Mehl für die Arbeitsfläche", "Salz zum Abschmecken",
	"Salz und Pfeffer zum Würzen", "Zucker zum Bestreuen", "Wasser zum Kochen", "Prise Salz", "1 Prise Salz",
	"Etwas Salz", "Weisser Pfeffer", "Schwarzer Pfeffer", "Grobes Salz", "Kaltes Wasser", "Natives Olivenöl",
	"Gemüse-Bouillon", "Meersalz-Flocken", "Bouillon, Gemüse", "Butter oder Öl",
}
var notCovered = []string{"Zitronensaft und Salz", "Karfiol", "Zitronensaft mit Salz", "Butter und Öl", "Muskat"}

func TestCovered(t *testing.T) {
	for _, s := range covered {
		if !pantry.Covered(s, pantry.DefaultStaples, true) {
			t.Errorf("%q should be covered", s)
		}
	}
}

func TestNotCovered(t *testing.T) {
	for _, s := range notCovered {
		if pantry.Covered(s, pantry.DefaultStaples, true) {
			t.Errorf("%q should not be covered", s)
		}
	}
}

func TestCoveredByABasicOfTwoWords(t *testing.T) {
	if !pantry.Covered("Crème fraîche", []string{"Crème fraîche"}, true) {
		t.Error("Crème fraîche")
	}
	if pantry.Covered("Crème double", []string{"Crème fraîche"}, true) {
		t.Error("Crème double")
	}
}

var everyday = []string{
	"Speiseöl", "Olivenöl", "Rapsöl", "Sonnenblumenöl", "Bratöl", "Meersalz", "Kochsalz", "Speisesalz", "Jodsalz",
	"Kräutersalz", "weisser Pfeffer", "Schwarzer Pfeffer", "Pfeffer aus der Mühle", "Kristallzucker", "Rohzucker",
	"Rohrzucker", "Puderzucker", "Vanillezucker", "Weissmehl", "Halbweissmehl", "Ruchmehl", "Weizenmehl", "Zopfmehl",
	"Leitungswasser", "Salzwasser", "Mineralwasser", "Gemüsebouillon", "Hühnerbouillon", "Fleischbouillon",
	"Rindsbouillon", "Gemüse-Bouillon", "Raps-Öl", "HOLL-Rapsöl", "Pflanzenöl", "Frittieröl", "Eiswasser",
	"Rinderbouillon", "Geflügelbouillon", "Sprudelwasser", "Feinkristallzucker", "Griesszucker", "Haushaltzucker",
	"Steinsalz",
}
var specialty = []string{
	"Trüffelöl", "Sesamöl", "Kokosöl", "Walnussöl", "Kürbiskernöl", "Chiliöl", "Fleur de Sel", "Rauchsalz",
	"Selleriesalz", "Cayennepfeffer", "Szechuanpfeffer", "Hagelzucker", "Gelierzucker", "Kokosblütenzucker",
	"Dinkelmehl", "Paniermehl", "Mandelmehl", "Kichererbsenmehl", "Maismehl", "Rosenwasser", "Orangenblütenwasser",
	"Kokoswasser", "Dashibouillon", "Trüffel-Öl", "Sesam-Öl", "Kokos-Wasser", "Dinkel-Mehl", "Cayenne-Pfeffer",
	"Erdnussöl", "Distelöl", "Kalbsbouillon", "Vollrohrzucker", "Backmehl", "Knöpflimehl",
}

func TestEverydayVariantsAreBasics(t *testing.T) {
	for _, s := range everyday {
		if !pantry.Covered(s, pantry.DefaultStaples, true) {
			t.Errorf("%q should be covered", s)
		}
	}
}

func TestSpecialtyVariantsAreMissing(t *testing.T) {
	for _, s := range specialty {
		if pantry.Covered(s, pantry.DefaultStaples, true) {
			t.Errorf("%q should be missing", s)
		}
	}
}

func TestOwnBasicsKeepTheCompoundRule(t *testing.T) {
	// A basic added in Settings: the word itself or the end of a compound, as before
	if !(pantry.Covered("Bergkäse", []string{"Käse"}, true) && pantry.Covered("Muskat", []string{"Muskat"}, true)) {
		t.Error("own basics")
	}
	// A specialty added on purpose counts
	if !pantry.Covered("Dinkelmehl", append(append([]string{}, pantry.DefaultStaples...), "Dinkelmehl"), true) {
		t.Error("Dinkelmehl")
	}
}

// covered(kinds=False) is for the shopping list (Task 8): only the basic itself counts.
func TestCoveredWithoutKinds(t *testing.T) {
	if !pantry.Covered("Salz", pantry.DefaultStaples, false) || pantry.Covered("Meersalz", pantry.DefaultStaples, false) {
		t.Error("kinds=false")
	}
}
