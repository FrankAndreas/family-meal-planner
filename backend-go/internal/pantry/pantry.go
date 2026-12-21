// Package pantry decides whether an ingredient someone has at home matches an ingredient of a recipe (pantry.py). It
// works the way a person would say it: plurals, compound words and a few regional names count; look-alikes that are a
// different food don't (spec 2026-11-01: a false tick is worse than a miss).
package pantry

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// DefaultStaples is what is always at home unless parents say otherwise.
var DefaultStaples = []string{"Salz", "Pfeffer", "Öl", "Wasser", "Zucker", "Mehl", "Bouillon"}

// synonyms are base forms (see base) that name the same thing; the first is the group's key.
var synonyms = [][]string{
	{"kartoffel", "hardopfel", "erdapfel"},
	{"rahm", "sahn"},
	{"ruebli", "karott", "mohr"},
	{"quark", "topf"},
	{"zucchetti", "zucchini"},
	{"nusslisalat", "feldsalat"},
}

var group = func() map[string][]string {
	m := map[string][]string{}
	for _, g := range synonyms {
		for _, w := range g {
			m[w] = g
		}
	}
	return m
}()

// forms is the synonym group of a base form, or the base form alone.
func forms(base string) []string {
	if g, ok := group[base]; ok {
		return g
	}
	return []string{base}
}

// exceptions are compounds that end in the typed word but are a different food: the start that gives them away.
var exceptions = map[string][]string{
	"lauch":     {"knob", "schnitt", "bar"},
	"kartoffel": {"suss"},
	"zwiebel":   {"fruhlings", "lauch"},
	"milch":     {"kokos", "butter", "mandel", "hafer", "soja"},
	"butt":      {"erdnuss"},
	"ei":        {"br", "salb", "kl"},
	"nuss":      {"muskat"},
	"apfel":     {"granat", "erd"},
	"ol":        {"karfi"},
}

var endings = []string{"en", "er", "n", "e", "s"}

// A final "s" after these stays: "Reis", "Mais", "Nuss" are no plurals.
var keepSAfter = []string{"i", "s"}

// letters is Python's [^\W\d_]+: alphanumerics but decimal digits and the underscore.
var letters = regexp.MustCompile(`[\p{L}\p{Nl}\p{No}]+`)

const (
	// The start of a compound counts only from this length on: "Lauch" finds "Lauchstange", "Ei" not "Eisbergsalat".
	minStart = 4
	// The rest of a compound before its head: "Halb|rahm" yes, "R|eis" and "Br|ei" no.
	minFront = 3
)

func hasAnySuffix(s string, suffixes []string) bool {
	for _, x := range suffixes {
		if strings.HasSuffix(s, x) {
			return true
		}
	}
	return false
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, x := range prefixes {
		if strings.HasPrefix(s, x) {
			return true
		}
	}
	return false
}

// base is _base: without one plural or inflection ending: "tomaten" and "tomate" give "tomat", "eier" "ei", "nusse"
// "nuss".
func base(word string) string {
	for _, ending := range endings {
		if ending == "s" && hasAnySuffix(word[:max(len(word)-1, 0)], keepSAfter) {
			continue
		}
		if strings.HasSuffix(word, ending) && utf8.RuneCountInString(word)-len(ending) >= 2 {
			return word[:len(word)-len(ending)]
		}
	}
	return word
}

// notStarts are words that start with a typed word but are a different food: "Butter" isn't "Buttermilch".
var notStarts = map[string]bool{base("buttermilch"): true, base("zitronengras"): true, base("kohlrabi"): true}

// describing is what makes a describing word of a food word: "mehl|ig", "mehl|igkochend".
var describing = []string{"ig", "lich", "isch"}

// bracketed is a text in brackets.
var bracketed = regexp.MustCompile(`\([^)]*\)`)

// isUpper is Python's str.isupper for one character.
func isUpper(r rune) bool { return unicode.IsUpper(r) || unicode.Is(unicode.Other_Uppercase, r) }

func firstUpper(w string) bool {
	r, _ := utf8.DecodeRuneInString(w)
	return isUpper(r)
}

// words are the words of an ingredient name that can name the food: nothing in brackets, and only the nouns when the
// name has capitalized words ("festkochende Kartoffeln" gives Kartoffeln).
func words(name string, nounsOnly bool) []string {
	found := letters.FindAllString(bracketed.ReplaceAllString(name, " "), -1)
	var nouns []string
	if nounsOnly {
		for _, w := range found {
			if firstUpper(w) {
				nouns = append(nouns, w)
			}
		}
	}
	if len(nouns) > 0 {
		found = nouns
	}
	out := make([]string, len(found))
	for i, w := range found {
		out[i] = base(pytext.SortKey(w))
	}
	return out
}

// typedWords is what someone typed, word by word, whatever the case: the part before a comma ("Lauch, in Ringen" gives
// Lauch).
func typedWords(text string) []string {
	head, _, _ := strings.Cut(text, ",")
	return words(head, false)
}

// Canonical is equal for plurals and synonyms: counts "Rahm" and "Sahne" once.
func Canonical(word string) string {
	typed := typedWords(word)
	out := make([]string, len(typed))
	for i, b := range typed {
		out[i] = forms(b)[0]
	}
	return strings.Join(out, " ")
}

// runeTail is the last n characters of s, and the rest before them.
func split(s string, tail int) (front, rest string) {
	r := []rune(s)
	return string(r[:len(r)-tail]), string(r[len(r)-tail:])
}

func matchesWord(typed, word string, strict bool) bool {
	if word == typed {
		return true
	}
	typedLen := utf8.RuneCountInString(typed)
	if strings.HasSuffix(word, typed) {
		front, _ := split(word, typedLen)
		if utf8.RuneCountInString(front) >= minFront {
			return !hasAnySuffix(front, exceptions[typed])
		}
	}
	if strict || typedLen < minStart || !strings.HasPrefix(word, typed) || notStarts[word] {
		return false
	}
	return !hasAnyPrefix(string([]rune(word)[typedLen:]), describing)
}

// Matches says whether the typed word matches this ingredient name. strict (for basics): the whole word or the end of a
// compound, never its start ("Salz" is in "Meersalz", not in "Salzkartoffeln").
func Matches(typed, ingredient string, strict bool) bool {
	// One typed word looks at the nouns only ("Mehl" isn't in "mehlige Kartoffeln"); several must all be there,
	// whatever the case ("crème fraîche" is in "Crème fraîche", not in "Crème double")
	typedList := typedWords(typed)
	if len(typedList) == 0 {
		return false
	}
	ws := words(ingredient, len(typedList) == 1)
	for _, b := range typedList {
		found := false
		for _, form := range forms(b) {
			for _, w := range ws {
				if matchesWord(form, w, strict) {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Python's \s: whitespace of Unicode (str.isspace), also the separators U+001C to U+001F.
const space = `[\t-\r\x{1c}-\x{20}\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

var (
	// Where an ingredient name stops naming the food: "Öl zum Braten", "Pfeffer aus der Mühle"
	purpose      = regexp.MustCompile(`(?i)` + space + `(?:zum|zur|für|fur|aus|nach|mit|von|vom|in|im|am|auf)` + space + `.*$`)
	alternatives = regexp.MustCompile(`(?i)` + space + `+oder` + space + `+`)
	together     = regexp.MustCompile(`(?i)` + space + `+und` + space + `+|` + space + `*[&/+]` + space + `*`)
)

// everydayKinds are the default basics' everyday kinds: another compound ("Trüffelöl", "Paniermehl", "Rosenwasser") is a
// specialty that's still to buy. A basic not listed here (one added in Settings) keeps the plain rule: the word itself
// or the end of a compound. A specialty that is at home anyway is added in Settings as its own basic.
var everydayKinds = map[string][]string{
	"Öl":      {"Speiseöl", "Olivenöl", "Rapsöl", "Sonnenblumenöl", "Bratöl", "Pflanzenöl", "Frittieröl"},
	"Salz":    {"Meersalz", "Kochsalz", "Speisesalz", "Jodsalz", "Kräutersalz", "Steinsalz"},
	"Pfeffer": {},
	"Zucker": {
		"Kristallzucker", "Feinkristallzucker", "Griesszucker", "Haushaltzucker", "Rohzucker", "Rohrzucker",
		"Puderzucker", "Vanillezucker",
	},
	"Mehl":     {"Weissmehl", "Halbweissmehl", "Ruchmehl", "Weizenmehl", "Zopfmehl"},
	"Wasser":   {"Leitungswasser", "Salzwasser", "Mineralwasser", "Sprudelwasser", "Eiswasser"},
	"Bouillon": {"Gemüsebouillon", "Hühnerbouillon", "Geflügelbouillon", "Fleischbouillon", "Rindsbouillon", "Rinderbouillon"},
}

var kinds = func() map[string]map[string]bool {
	m := map[string]map[string]bool{}
	for basic, list := range everydayKinds {
		set := map[string]bool{}
		for _, kind := range list {
			set[base(pytext.SortKey(kind))] = true
		}
		m[base(pytext.SortKey(basic))] = set
	}
	return m
}()

// hyphenated is a word, a hyphenated one as a whole.
var hyphenated = regexp.MustCompile(`[\p{L}\p{Nl}\p{No}]+(?:-[\p{L}\p{Nl}\p{No}]+)*`)

type basicWord struct {
	joined string
	parts  []string
}

// basicWords are the words of an ingredient for the basics check, a hyphenated one as a whole and by its parts:
// ("trüffelöl", ("truffel", "öl")) for "Trüffel-Öl", so a hyphen can't turn a specialty into the plain basic. Only
// nouns, as in words.
func basicWords(part string) []basicWord {
	found := hyphenated.FindAllString(bracketed.ReplaceAllString(part, " "), -1)
	var nouns []string
	for _, w := range found {
		if firstUpper(w) {
			nouns = append(nouns, w)
		}
	}
	if len(nouns) > 0 {
		found = nouns
	}
	out := make([]basicWord, len(found))
	for i, w := range found {
		pieces := strings.Split(w, "-")
		parts := make([]string, len(pieces))
		for j, p := range pieces {
			parts[j] = base(pytext.SortKey(p))
		}
		out[i] = basicWord{base(pytext.SortKey(strings.ReplaceAll(w, "-", ""))), parts}
	}
	return out
}

// isBasicWord says whether this word of an ingredient is the basic. For a default basic: itself or one of its everyday
// kinds, a hyphenated word as a whole ("Raps-Öl") or by a part that is an everyday kind ("HOLL-Rapsöl",
// "Meersalz-Flocken"), never by a bare basic part ("Trüffel-Öl"); else the plain rule.
func isBasicWord(stapleBase string, w basicWord) bool {
	set, ok := kinds[stapleBase]
	if !ok {
		for _, form := range forms(stapleBase) {
			for _, word := range append([]string{w.joined}, w.parts...) {
				if matchesWord(form, word, true) {
					return true
				}
			}
		}
		return false
	}
	if w.joined == stapleBase || set[w.joined] {
		return true
	}
	for _, p := range w.parts {
		if set[p] {
			return true
		}
	}
	return false
}

// Covered says whether the ingredient is a basic. Read up to a comma (the rest describes it); each thing it names
// together ("Salz und Pfeffer") must be a basic, of alternatives ("Butter oder Öl") one is enough. "Zitronensaft und
// Salz" is no basic: the lemon juice is still to buy.
//
// kinds false (the shopping list, spec 2026-11-06): only the basic itself counts, never a kind or compound of it. 500 g
// Zopfmehl for a Zopf is still to buy; a line wrongly left to buy costs a tap, one wrongly dropped is missed.
func Covered(ingredient string, staples []string, withKinds bool) bool {
	name, _, _ := strings.Cut(bracketed.ReplaceAllString(ingredient, " "), ",")

	isBasic := func(part string) bool {
		part = pytext.Strip(purpose.ReplaceAllString(" "+pytext.Strip(part), ""))
		if part == "" {
			return false
		}
		ws := basicWords(part)
		for _, staple := range staples {
			bases := typedWords(staple)
			if len(bases) == 1 && withKinds {
				for _, w := range ws {
					if isBasicWord(bases[0], w) {
						return true
					}
				}
			}
			if len(bases) == 1 && !withKinds {
				for _, w := range ws {
					for _, form := range forms(bases[0]) {
						if w.joined == form {
							return true
						}
					}
				}
			}
			if len(bases) > 1 && Matches(staple, part, true) {
				return true
			}
		}
		return false
	}

	for _, alternative := range alternatives.Split(name, -1) {
		all := true
		for _, part := range together.Split(alternative, -1) {
			if !isBasic(part) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}
