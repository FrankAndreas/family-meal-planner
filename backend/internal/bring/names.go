package bring

// Ingredient names as Bring! knows them (issue #70) (bring_names.py). A recipe says "mehligkochende Kartoffeln" or
// "glatter Peterli"; Bring! sorts and shows an icon only for its own articles ("Kartoffeln", "Petersilie"), everything
// else lands under "Eigene Artikel". So the shopping list names the food by its noun, mapped to Bring!'s article where
// one fits, and the describing words go to the amount text Bring! shows under the item.
//
// Rules only, no AI: a name that matches nothing stays as the recipe wrote it (without the describing words).

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/frankandreas/family-meal-planner/backend/internal/ingredients"
	"github.com/frankandreas/family-meal-planner/backend/internal/pantry"
	"github.com/frankandreas/family-meal-planner/backend/internal/pyjson"
	"github.com/frankandreas/family-meal-planner/backend/internal/pytext"
)

// Bring!'s de-CH catalog (https://web.getbring.com/locale/articles.de-CH.json, sections left out): article id → the name
// the Swiss app shows. Bring! recognizes an item by its id ("Rote Bete" shows as "Randen").
//
//go:embed bring_articles.json
var articlesFile []byte

type alias struct {
	name string
	// unit is the unit of an amount without one: "1 Knoblauchzehe" is 1 clove, not 1 bulb
	unit string
}

// aliases are names Bring! has no article for that mean one it has, as canonical() reads them.
var aliases = map[string]alias{
	"peterli":      {"Petersilie", ""},
	"knoblauchzeh": {"Knoblauch", "clove"},
	"vollrahm":     {"Rahm", ""},
	"halbrahm":     {"Rahm", ""},
	"schlagrahm":   {"Rahm", ""},
	"eigelb":       {"Eier", ""},
	"eiweiss":      {"Eier", ""},
	"eiklar":       {"Eier", ""},
	"zitronensaft": {"Zitrone", ""},
}

// Where the name stops naming the food: "Entrecôtes vom Rind à je ca. 180 g", "Öl zum Braten"
var tail = regexp.MustCompile(`(?i)\s(?:zum|zur|für|fur|aus|nach|mit|von|vom|à|je|ca\.)\s.*$`)

// Lengths aren't units a recipe amount can have; "2 cm Ingwer" is read as 2 and "cm Ingwer"
var lengths = map[string]bool{"cm": true, "mm": true}

var brackets = regexp.MustCompile(`\s*\([^)]*\)`)

// Name is ShoppingName: the food, the describing words, and the unit for an amount the recipe gave none (see aliases;
// "" is none).
type Name struct {
	Name   string
	Detail string
	Unit   string
}

type article struct{ id, name string }

var (
	articlesOnce sync.Once
	byCanonical  map[string]article
	articlesList []article
)

// loadArticles is articles() and _by_canonical(): canonical() of an article's name (and of its id) → (id, name), the
// first article in the file's order winning.
func loadArticles() {
	articlesOnce.Do(func() {
		pairs, ok := pyjson.Members(articlesFile)
		if !ok {
			panic("bring: bring_articles.json is no JSON object")
		}
		byCanonical = map[string]article{}
		for _, p := range pairs {
			var name string
			if err := json.Unmarshal(p.Value, &name); err != nil {
				panic("bring: bring_articles.json: " + err.Error())
			}
			a := article{p.Key, name}
			articlesList = append(articlesList, a)
			for _, text := range []string{a.id, a.name} {
				if _, seen := byCanonical[pantry.Canonical(text)]; !seen {
					byCanonical[pantry.Canonical(text)] = a
				}
			}
		}
	})
}

// ArticleID is article_id: what Bring! gets as the item: the article's id for a catalog name, else the name itself.
func ArticleID(name string) string {
	loadArticles()
	if a, ok := byCanonical[pantry.Canonical(name)]; ok {
		return a.id
	}
	return name
}

// ArticleNames are the names Bring! knows, as the Swiss app shows them.
func ArticleNames() []string {
	loadArticles()
	names := make([]string, len(articlesList))
	for i, a := range articlesList {
		names[i] = a.name
	}
	return names
}

// ArticleName is a typed name as Bring! shows it if that is one of its articles ("rote bete" is "Randen"), else the name.
func ArticleName(name string) string {
	loadArticles()
	if a, ok := byCanonical[pantry.Canonical(name)]; ok {
		return a.name
	}
	return name
}

// describing is _describing: a word that isn't capitalized.
func describing(word string) bool {
	r, _ := utf8.DecodeRuneInString(word)
	return !(unicode.IsUpper(r) || unicode.Is(unicode.Other_Uppercase, r))
}

// ShoppingName is shopping_name: the name for the shopping list: "mehligkochende Kartoffeln" → Kartoffeln
// ("mehligkochende"), "glatter Peterli" → Petersilie ("glatter"). A name without a capitalized word (not German) stays as
// it is.
func ShoppingName(name string) Name {
	loadArticles()
	text := pytext.Strip(brackets.ReplaceAllString(strings.Join(pytext.Split(name), " "), ""))
	main, after, _ := strings.Cut(text, ",")
	var details []string
	if loc := tail.FindStringIndex(main); loc != nil {
		details = append(details, pytext.Strip(main[loc[0]:loc[1]]))
		main = main[:loc[0]]
	}
	words := pytext.Split(main)
	head := -1
	for i, w := range words {
		if !describing(w) {
			head = i
			break
		}
	}
	if head < 0 {
		return Name{Name: pytext.Strip(name)}
	}
	var before []string
	for _, w := range words[:head] {
		if !ingredients.IsUnitWord(w) && !lengths[strings.ToLower(w)] {
			before = append(before, w)
		}
	}
	details = append([]string{strings.Join(before, " ")}, append(details, pytext.Strip(after))...)
	food := strings.Join(words[head:], " ")
	unit := ""
	if a, ok := aliases[pantry.Canonical(food)]; ok {
		food, unit = a.name, a.unit
	}
	if a, ok := byCanonical[pantry.Canonical(food)]; ok {
		food = a.name
	}
	var kept []string
	for _, d := range details {
		if d != "" {
			kept = append(kept, d)
		}
	}
	return Name{Name: food, Detail: strings.Join(kept, ", "), Unit: unit}
}
