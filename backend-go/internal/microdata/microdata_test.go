package microdata

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

const page = `<html><body>
<div itemscope itemtype="https://schema.org/Recipe">
  <h1 itemprop="name">Wähe  &amp; Co</h1>
  <meta itemprop="recipeYield" content="6 Stück">
  <meta itemprop="prepTime" content="PT15M">
  <img itemprop="image" src="https://img.example/a.jpg">
  <span itemprop="recipeIngredient">200 g Mehl</span>
  <span itemprop="recipeIngredient" class="Ingredient">1 Prise <b>Salz</span>
  <ul itemprop="recipeInstructions"><li>Mischen</ul>
  <div itemprop="aggregateRating" itemscope itemtype="https://schema.org/AggregateRating"><span itemprop="name">Bewertung</span></div>
  <noscript><span itemprop="keywords">Apero</span></noscript>
</div>
<div itemscope itemtype="https://schema.org/Recipe"><span itemprop="name">Zweites</span></div>
</body></html>`

func TestReadsTheFirstRecipeOnly(t *testing.T) {
	node := RecipeNode(page, nil)
	if node["name"] != "Wähe & Co" || node["recipeYield"] != "6 Stück" || node["prepTime"] != "PT15M" {
		t.Errorf("%v", node)
	}
	if !reflect.DeepEqual(node["image"], []any{"https://img.example/a.jpg"}) {
		t.Errorf("image %v", node["image"])
	}
	// An unclosed <b> closes with the span around it
	ingredients := node["recipeIngredient"].([]any)
	if len(ingredients) != 2 || ingredients[0] != "200 g Mehl" || ingredients[1] != "1 Prise Salz" {
		t.Errorf("ingredients %q", ingredients)
	}
	if node["keywords"] != "Apero" {
		t.Errorf("a tag inside noscript is a tag: %v", node["keywords"])
	}
	// Another item's properties are not the recipe's: the rating's name is no second name
	if node["name"] != "Wähe & Co" || node["aggregateRating"] == nil {
		t.Errorf("%v", node)
	}
}

func TestKeepIngredientDecides(t *testing.T) {
	node := RecipeNode(page, func(attrs map[string]string) bool { return attrs["class"] == "Ingredient" })
	if got := node["recipeIngredient"]; !reflect.DeepEqual(got, []any{"1 Prise Salz"}) {
		t.Errorf("%q", got)
	}
}

func TestNoRecipe(t *testing.T) {
	for _, p := range []string{"", "<p>x</p>", `<div itemscope itemtype="https://schema.org/Person"><span itemprop="name">A</span></div>`,
		`<div itemscope itemtype="https://schema.org/Recipe"></div>`} {
		if node := RecipeNode(p, nil); node != nil {
			t.Errorf("%q: %v", p, node)
		}
		if _, ok := FromHTML(p, "https://x", nil); ok {
			t.Errorf("%q: a draft", p)
		}
	}
}

// A hostile page of many open tags and end tags that close nothing (2.7 MB took 6.5 minutes when every end tag scanned the
// whole stack of open elements) is read in a moment.
func TestALargeHostilePageIsReadQuickly(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<div itemscope itemtype="https://schema.org/Recipe"><span itemprop="name">Wähe</span>`)
	for range 300_000 {
		b.WriteString(`<a>`)
	}
	for range 300_000 {
		b.WriteString(`</i>`)
	}
	for range 300_000 {
		b.WriteString(`</a>`)
	}
	started := time.Now()
	node := RecipeNode(b.String(), nil)
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("a %d byte page took %v", b.Len(), took)
	}
	if node["name"] != "Wähe" {
		t.Errorf("%v", node)
	}
}
