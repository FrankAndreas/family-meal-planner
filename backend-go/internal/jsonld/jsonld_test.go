package jsonld

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The pages are the Python tests' own (tests/pages).
func readPage(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "pages", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestGraphRecipe(t *testing.T) {
	draft, ok := FromHTML(readPage(t, "swissmilk-like.html"), "https://www.swissmilk.ch/de/rezepte/a/")
	if !ok {
		t.Fatal("no recipe")
	}
	if draft.Title != "Älplermagronen" || draft.Language == nil || *draft.Language != "de" {
		t.Errorf("title %q, language %v", draft.Title, draft.Language)
	}
	if draft.Servings != 4 || draft.ServingsUnit != nil {
		t.Errorf("servings %v %v", draft.Servings, draft.ServingsUnit)
	}
	if draft.PrepMinutes == nil || *draft.PrepMinutes != 20 || draft.CookMinutes == nil || *draft.CookMinutes != 65 {
		t.Errorf("minutes %v %v", draft.PrepMinutes, draft.CookMinutes)
	}
	i := draft.Ingredients[1]
	if i.Amount == nil || *i.Amount != 300 || i.Unit == nil || *i.Unit != "g" || i.Name != "Kartoffeln" || i.Note != "festkochend" {
		t.Errorf("ingredient %+v", i)
	}
	if want := []string{"Sauce: Rahm & Käse aufkochen.", "Alles mischen."}; !reflect.DeepEqual(draft.Steps, want) {
		t.Errorf("steps %q", draft.Steps)
	}
	if !reflect.DeepEqual(draft.Tags, []string{"Pasta", "Käse", "Kartoffeln"}) || !reflect.DeepEqual(draft.Categories, []string{"main"}) {
		t.Errorf("tags %q categories %q", draft.Tags, draft.Categories)
	}
	if draft.ImageURL == nil || *draft.ImageURL != "https://img.example.ch/a.jpg" {
		t.Errorf("image %v", draft.ImageURL)
	}
	if draft.SourceURL != "https://www.swissmilk.ch/de/rezepte/a/" || len(draft.Uncertain) != 0 || draft.Uncertain == nil {
		t.Errorf("source %q uncertain %v", draft.SourceURL, draft.Uncertain)
	}
}

func TestPlainRecipeOtherYield(t *testing.T) {
	draft, ok := FromHTML(readPage(t, "blog-plain.html"), "https://blog.example/w")
	if !ok {
		t.Fatal("no recipe")
	}
	if draft.Servings != 1 || draft.ServingsUnit == nil || *draft.ServingsUnit != "Blech" {
		t.Errorf("servings %v %v", draft.Servings, draft.ServingsUnit)
	}
	if !reflect.DeepEqual(draft.Steps, []string{"Teig auslegen.", "Äpfel darauf."}) {
		t.Errorf("steps %q", draft.Steps)
	}
	i := draft.Ingredients[0]
	if i.Amount == nil || *i.Amount != 1 || i.Unit != nil || i.Name != "Kuchenteig" || i.Note != "" {
		t.Errorf("ingredient %+v", i)
	}
	if draft.Language != nil {
		t.Errorf("language %v", *draft.Language)
	}
}

func TestNoRecipe(t *testing.T) {
	if _, ok := FromHTML(readPage(t, "no-recipe.html"), "https://x"); ok {
		t.Error("recipe in no-recipe.html")
	}
	if _, ok := FromHTML("<html>nothing</html>", "https://x"); ok {
		t.Error("recipe in nothing")
	}
}

func node(pairs ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i < len(pairs); i += 2 {
		m[pairs[i].(string)] = pairs[i+1]
	}
	return m
}

func TestCategorySplitFromTags(t *testing.T) {
	draft, _ := FromNode(node("name", "Wähe", "keywords", "schnell", "recipeCategory", "Hauptgericht, Vegetarisch"), "https://x")
	if !reflect.DeepEqual(draft.Categories, []string{"main"}) || !reflect.DeepEqual(draft.Tags, []string{"schnell", "Vegetarisch"}) {
		t.Errorf("%q %q", draft.Categories, draft.Tags)
	}
}

func TestAllValuesAreCategories(t *testing.T) {
	draft, _ := FromNode(node("name", "Wähe", "recipeCategory", []any{"Hauptgericht", "Dessert"}), "https://x")
	if !reflect.DeepEqual(draft.Categories, []string{"main", "dessert"}) || len(draft.Tags) != 0 || draft.Tags == nil {
		t.Errorf("%q %q", draft.Categories, draft.Tags)
	}
}

func TestCategoriesDontUseUpTheTags(t *testing.T) {
	draft, _ := FromNode(node("name", "Wähe", "recipeCategory", "Hauptgericht, Apéro", "keywords", "a, b, c, d, e, f"), "https://x")
	if !reflect.DeepEqual(draft.Categories, []string{"apero", "main"}) || !reflect.DeepEqual(draft.Tags, []string{"a", "b", "c", "d", "e"}) {
		t.Errorf("%q %q", draft.Categories, draft.Tags)
	}
}

// Not in Python's tests: what the shared helpers do with the values JSON-LD sites send.
func TestValuesOfAllKinds(t *testing.T) {
	page := func(body string) string {
		return `<script type="application/ld+json">` + body + `</script>`
	}
	for name, c := range map[string]struct {
		node    string
		servers float64
		unit    string
		minutes int64
	}{
		"number yield":    {`{"@type":"Recipe","name":"x","recipeYield":6,"totalTime":"PT1H30M"}`, 6, "", 90},
		"float yield":     {`{"@type":"Recipe","name":"x","recipeYield":2.5,"totalTime":"PT45M"}`, 2.5, "", 45},
		"too many":        {`{"@type":"Recipe","name":"x","recipeYield":"500 Stück","totalTime":"PT0M"}`, 4, "Stück", 0},
		"word first":      {`{"@type":"Recipe","name":"x","recipeYield":["12","12 Stück"],"totalTime":"P1DT2H"}`, 12, "Stück", 120},
		"people":          {`{"@type":"Recipe","name":"x","recipeYield":"4 Portionen"}`, 4, "", -1},
		"entities":        {`{"@type":["Thing","Recipe"],"name":"Brot &amp; Salz","recipeYield":"3,5 Brote"}`, 3.5, "Brote", -1},
		"main entity":     {`{"mainEntity":{"@type":"Recipe","name":"x","recipeYield":"1"}}`, 1, "", -1},
		"list at the top": {`[{"@type":"WebSite"},{"@type":"Recipe","name":"x"}]`, 4, "", -1},
	} {
		draft, ok := FromHTML(page(c.node), "https://x")
		if !ok {
			t.Errorf("%s: no recipe", name)
			continue
		}
		unit := ""
		if draft.ServingsUnit != nil {
			unit = *draft.ServingsUnit
		}
		cook := int64(-1)
		if draft.CookMinutes != nil {
			cook = *draft.CookMinutes
		}
		if draft.Servings != c.servers || unit != c.unit || cook != c.minutes {
			t.Errorf("%s: %v %q %v", name, draft.Servings, unit, cook)
		}
	}
	// The second block counts when the first holds no recipe or can't be read
	both := page(`{broken`) + page(`{"@type":"Recipe","name":"zweiter"}`)
	if draft, ok := FromHTML(both, "https://x"); !ok || draft.Title != "zweiter" {
		t.Errorf("%v %v", draft.Title, ok)
	}
	// A recipe without a name is none, and the next block is tried
	nameless := page(`{"@type":"Recipe"}`) + page(`{"@type":"Recipe","name":"benannt"}`)
	if draft, ok := FromHTML(nameless, "https://x"); !ok || draft.Title != "benannt" {
		t.Errorf("%v %v", draft.Title, ok)
	}
	if _, ok := FromHTML(page(`{"@type":"Recipe","name":"x"} trailing`), "https://x"); ok {
		t.Error("data after the document")
	}
}

func TestPageImage(t *testing.T) {
	for name, c := range map[string]struct{ page, want string }{
		"og:image": {`<meta property="og:image" content="/img/a.jpg?x=1&amp;y=2">`, "https://blog.example/img/a.jpg?x=1&y=2"},
		"by name":  {`<meta name="OG:Image" content="https://cdn.example/a.jpg">`, "https://cdn.example/a.jpg"},
		"recipe":   {`<script type="application/ld+json">{"@type":"Recipe","name":"x","image":"//cdn.example/r.jpg"}</script>`, ""},
		"recipe 2": {`<script type="application/ld+json">{"@type":"Recipe","name":"x","image":["https://cdn.example/r.jpg"]}</script>`, "https://cdn.example/r.jpg"},
		"none":     {`<p>nothing</p>`, ""},
		"not web":  {`<meta property="og:image" content="javascript:alert(1)">`, ""},
	} {
		got, ok := PageImage(c.page, "https://blog.example/rezept/w")
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q %v", name, got, ok)
		}
	}
}

func TestTextAsPythonShowsIt(t *testing.T) {
	for in, want := range map[string]string{"a  b\n c": "a b c", "Rahm &amp; Käse <b>aufkochen</b> .": "Rahm & Käse aufkochen.", "x ,y": "x,y"} {
		if got := text(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	for in, want := range map[string]string{"4": "4", "4.0": "4.0", "1E2": "100.0", "1e16": "1e+16", "0.00001": "1e-05", "2.50": "2.5"} {
		if got := number(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if got := splitLines("a\r\nb\rc\n\nd\u0085e"); !reflect.DeepEqual(got, []string{"a", "b", "c", "", "d", "e"}) {
		t.Errorf("%q", got)
	}
	if !strings.Contains(quote("it's"), `"`) {
		t.Error(quote("it's"))
	}
}
