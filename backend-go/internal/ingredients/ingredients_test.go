package ingredients

import (
	"testing"
)

func TestParseLine(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	s := func(v string) *string { return &v }
	for _, c := range []struct {
		line   string
		amount *float64
		unit   *string
		name   string
		note   string
	}{
		{"200 g Mehl", f(200), s("g"), "Mehl", ""},
		{"2 dl Rahm", f(2), s("dl"), "Rahm", ""},
		{"1 EL Öl", f(1), s("tbsp"), "Öl", ""},
		{"½ TL Salz", f(0.5), s("tsp"), "Salz", ""},
		{"1–2 Zwiebeln, fein gehackt", f(1), nil, "Zwiebeln", "1–2, fein gehackt"},
		{"Salz und Pfeffer", nil, nil, "Salz und Pfeffer", ""},
		{"3 Eier", f(3), nil, "Eier", ""},
		{"1 Prise Salz", f(1), s("pinch"), "Salz", ""},
		{"2 Knoblauchzehen", f(2), nil, "Knoblauchzehen", ""},
		{"1 Bund Petersilie", f(1), s("bunch"), "Petersilie", ""},
		{"400 g Hörnli (z. B. Barilla)", f(400), s("g"), "Hörnli", "z. B. Barilla"},
		{"2 cups flour", f(2), nil, "cups flour", ""},
		{"1 tbsp olive oil", f(1), s("tbsp"), "olive oil", ""},
		{"1 1/2 tsp baking powder", f(1.5), s("tsp"), "baking powder", ""},
		{"1,5 kg Rindsbraten", f(1.5), s("kg"), "Rindsbraten", ""},
		{"5 cl Weisswein", f(50), s("ml"), "Weisswein", ""},
		{"2 Stk. Peperoni", f(2), s("piece"), "Peperoni", ""},
		{"1 Dose Tomaten (400 g)", f(1), s("can"), "Tomaten", "400 g"},
		{"1 Pck. Vanillezucker", f(1), s("pack"), "Vanillezucker", ""},
		{"1 Handvoll Rucola", f(1), s("handful"), "Rucola", ""},
		{"  ", nil, nil, "", ""},
		{"2 cm frisch geriebener Ingwer", f(1), s("piece"), "frisch geriebener Ingwer", "2 cm"},
		{"1–2 cm Ingwer", f(1), s("piece"), "Ingwer", "1–2 cm"},
		// Not in Python's test: the rounding to 4 places, a zero denominator, digits of another script
		{"1/3 TL Salz", f(0.3333), s("tsp"), "Salz", ""},
		{"1/0 Eier", nil, nil, "Eier", ""},
		{"٣ Eier", f(3), nil, "Eier", ""},
	} {
		got := Parse(c.line)
		same := func(a, b *float64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
		sameUnit := c.unit == nil && got.Unit == nil || c.unit != nil && got.Unit != nil && *c.unit == *got.Unit
		if !same(got.Amount, c.amount) || !sameUnit || got.Name != c.name || got.Note != c.note {
			t.Errorf("%q: got %v %v %q %q", c.line, got.Amount, got.Unit, got.Name, got.Note)
		}
	}
}
