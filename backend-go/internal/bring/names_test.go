package bring_test

// Ingredient names as Bring! knows them, issue #70 (tests/test_bring_names.py).

import (
	"encoding/json"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/bring"
)

func decode(t *testing.T, text string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), v); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
}

func TestShoppingName(t *testing.T) {
	for _, c := range []struct {
		name string
		want bring.Name
	}{
		{"Milch", bring.Name{Name: "Milch"}},
		{"mehligkochende Kartoffeln", bring.Name{Name: "Kartoffeln", Detail: "mehligkochende"}},
		{"glatter Peterli", bring.Name{Name: "Petersilie", Detail: "glatter"}},
		{"Knoblauchzehe", bring.Name{Name: "Knoblauch", Unit: "clove"}},
		{"Eigelb", bring.Name{Name: "Eier"}},
		{"dunkle Schokolade", bring.Name{Name: "Schokolade", Detail: "dunkle"}},
		{"cm frisch geriebener Ingwer", bring.Name{Name: "Ingwer", Detail: "frisch geriebener"}},
		{"Entrecôtes vom Rind à je ca. 180 g", bring.Name{Name: "Entrecôtes", Detail: "vom Rind à je ca. 180 g"}},
		{"Öl zum Braten", bring.Name{Name: "Öl", Detail: "zum Braten"}},
		{"Gruyère AOP", bring.Name{Name: "Gruyère AOP"}},
		{"Hörnli (z. B. Barilla)", bring.Name{Name: "Hörnli"}},
		{"olive oil", bring.Name{Name: "olive oil"}},
	} {
		if got := bring.ShoppingName(c.name); got != c.want {
			t.Errorf("ShoppingName(%q) = %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestArticleIDIsBringSIDForACatalogNameElseTheName(t *testing.T) {
	// Shown as "Randen" by the Swiss app
	for name, want := range map[string]string{"Randen": "Rote Bete", "Kartoffeln": "Kartoffeln", "Schalotte": "Schalotte"} {
		if got := bring.ArticleID(name); got != want {
			t.Errorf("ArticleID(%q) = %q, want %q", name, got, want)
		}
	}
}
