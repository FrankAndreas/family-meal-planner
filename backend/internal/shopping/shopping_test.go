package shopping_test

// Combining the week's ingredients into a shopping list (tests/test_shopping.py).

import (
	"reflect"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend/internal/shopping"
)

func amount(a float64) *float64 { return &a }

func src(name string, a *float64, unit, meal string) shopping.Source {
	return shopping.Source{Name: name, Amount: a, Unit: unit, Meal: meal}
}

func line(t *testing.T, lines []shopping.Line, name string) shopping.Line {
	t.Helper()
	for _, l := range lines {
		if l.Key == pytext.SortKey(name) {
			return l
		}
	}
	t.Fatalf("no line %q in %v", name, lines)
	return shopping.Line{}
}

// parts are (amount, unit) pairs: unit "" is none.
func p(a float64, unit string) shopping.Part { return shopping.Part{Amount: a, Unit: unit} }

func amounts(l shopping.Line) []shopping.Part {
	out := make([]shopping.Part, len(l.Amounts))
	for i, a := range l.Amounts {
		out[i] = p(a.Amount, a.Unit)
	}
	return out
}

func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// addUp is AddUp without whether Python holds an int (see TestAddUpIntsAsPythonHoldsThem).
func addUp(in []shopping.Part) []shopping.Part {
	out := shopping.AddUp(in)
	for i := range out {
		out[i].IsInt = false
	}
	return out
}

func TestSameNameSameUnitAdds(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Hörnli", amount(200), "g", "A"), src("Hörnli", amount(300), "g", "B")}, nil, nil, nil)
	if len(lines) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	same(t, amounts(lines[0]), []shopping.Part{p(500, "g")})
}

func TestCaseAndAccentsCombine(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Rüebli", amount(1), "piece", "A"), src("rüebli", amount(2), "piece", "B")}, nil, nil, nil)
	// Bring!'s Swiss catalog calls them Karotten (issue #70)
	if len(lines) != 1 || lines[0].Name != "Karotten" {
		t.Fatalf("lines = %v", lines)
	}
	same(t, amounts(lines[0]), []shopping.Part{p(3, "piece")})
}

func TestMassAddsAcrossUnits(t *testing.T) {
	same(t, addUp([]shopping.Part{p(200, "g"), p(0.5, "kg")}), []shopping.Part{p(700, "g")})
	same(t, addUp([]shopping.Part{p(800, "g"), p(0.5, "kg")}), []shopping.Part{p(1.3, "kg")})
}

func TestVolumeAddsAcrossUnits(t *testing.T) {
	same(t, addUp([]shopping.Part{p(3, "dl"), p(4, "dl")}), []shopping.Part{p(7, "dl")})
	same(t, addUp([]shopping.Part{p(5, "dl"), p(1, "l")}), []shopping.Part{p(1.5, "l")})
	same(t, addUp([]shopping.Part{p(50, "ml"), p(20, "ml")}), []shopping.Part{p(70, "ml")})
}

func TestUnitsThatDontAddStayOnOneLine(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Petersilie", amount(1), "bunch", "A"), src("Petersilie", amount(50), "g", "B")}, nil, nil, nil)
	if len(lines) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	same(t, amounts(lines[0]), []shopping.Part{p(1, "bunch"), p(50, "g")})
}

func TestUnitlessAmountIsItsOwnUnit(t *testing.T) {
	same(t, addUp([]shopping.Part{p(2, ""), p(3, "")}), []shopping.Part{p(5, "")})
	same(t, addUp([]shopping.Part{p(2, ""), p(100, "g")}), []shopping.Part{p(2, ""), p(100, "g")})
}

func TestNoAmountAddsNothing(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Pfeffer", nil, "", "A"), src("Pfeffer", amount(1), "pinch", "B")}, nil, nil, nil)
	same(t, amounts(lines[0]), []shopping.Part{p(1, "pinch")})
	lines = shopping.Combine([]shopping.Source{src("Pfeffer", nil, "", "A"), src("Pfeffer", nil, "", "B")}, nil, nil, nil)
	if len(lines[0].Amounts) != 0 {
		t.Fatalf("amounts = %v", lines[0].Amounts)
	}
}

func TestMealsListedOnceInOrder(t *testing.T) {
	var sources []shopping.Source
	for _, m := range []string{"Lasagne", "Suppe", "Lasagne"} {
		sources = append(sources, src("Rüebli", amount(1), "piece", m))
	}
	same(t, shopping.Combine(sources, nil, nil, nil)[0].Meals, []string{"Lasagne", "Suppe"})
}

func TestStaplesMarked(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Salz", amount(1), "tsp", "A"), src("Hörnli", amount(200), "g", "A")}, nil, []string{"Salz"}, nil)
	if !line(t, lines, "Salz").Staple || line(t, lines, "Hörnli").Staple {
		t.Fatalf("lines = %v", lines)
	}
}

func names(lines []shopping.Line) []string {
	out := []string{}
	for _, l := range lines {
		out = append(out, l.Name)
	}
	return out
}

func TestLinesInOrderOfFirstAppearance(t *testing.T) {
	sources := []shopping.Source{src("Hörnli", amount(200), "g", "A"), src("Käse", amount(100), "g", "A"), src("hörnli", amount(100), "g", "B")}
	same(t, names(shopping.Combine(sources, []shopping.Extra{{"Brot", ""}}, nil, nil)), []string{"Hörnli", "Käse", "Brot"})
}

func TestExtraJoinsLineOfSameName(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Hörnli", amount(200), "g", "A")}, []shopping.Extra{{"hörnli", "1 Pack"}}, nil, nil)
	if len(lines) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	same(t, lines[0].Extras, []string{"1 Pack"})
	same(t, amounts(lines[0]), []shopping.Part{p(200, "g")})
}

func TestExtraAloneIsItsOwnLine(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Hörnli", amount(200), "g", "A")}, []shopping.Extra{{"WC-Papier", ""}}, nil, nil)
	last := lines[len(lines)-1]
	if last.Key != shopping.LineKey("WC-Papier") || last.Name != "WC-Papier" || len(last.Amounts) != 0 || len(last.Meals) != 0 {
		t.Fatalf("last = %+v", last)
	}
	same(t, last.Extras, []string{""})
}

var defaultStaples = []string{"Salz", "Pfeffer", "Öl", "Wasser", "Zucker", "Mehl", "Bouillon"}

// staplesOf: staple or not, by the name as the recipe wrote it (each its own meal; 100 g, so none is a small amount).
func staplesOf(names []string, staples []string) map[string]bool {
	var sources []shopping.Source
	for _, n := range names {
		sources = append(sources, src(n, amount(100), "g", n))
	}
	out := map[string]bool{}
	for _, l := range shopping.Combine(sources, nil, staples, nil) {
		for _, meal := range l.Meals {
			out[meal] = l.Staple
		}
	}
	return out
}

func all(names []string, v bool) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = v
	}
	return out
}

// On the shopping list a kind of a staple is still to buy: 500 g Zopfmehl for a Zopf isn't "usually at home".
func TestOnlyTheStapleItselfStartsDropped(t *testing.T) {
	kinds := []string{"Zopfmehl", "Olivenöl", "Puderzucker", "Gemüsebouillon", "Mineralwasser", "Meersalz"}
	same(t, staplesOf(kinds, defaultStaples), all(kinds, false))
}

func TestStaplesAsRecipesWriteThem(t *testing.T) {
	names := []string{"Salz", "Mehl", "frisch gemahlener Pfeffer", "Salz und Pfeffer", "Öl zum Braten", "Pfeffer, aus der Mühle"}
	same(t, staplesOf(names, defaultStaples), all(names, true))
}

func TestStapleAddedInSettingsMatchesItselfOnly(t *testing.T) {
	same(t, staplesOf([]string{"Reis", "Basmatireis"}, []string{"Reis"}), map[string]bool{"Reis": true, "Basmatireis": false})
}

// --- Bring! names (issue #70) ---

type named struct {
	Name    string
	Details []string
}

func TestDescribingWordsMoveToDetailsAndNamesMapToBringArticles(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("mehligkochende Kartoffeln", amount(800), "g", "A"), src("glatter Peterli", amount(1), "bunch", "A")}, nil, nil, nil)
	got := []named{}
	for _, l := range lines {
		got = append(got, named{l.Name, l.Details})
	}
	same(t, got, []named{{"Kartoffeln", []string{"mehligkochende"}}, {"Petersilie", []string{"glatter"}}})
}

type namedAmounts struct {
	Name    string
	Amounts []shopping.Part
}

func TestPluralsAndSynonymsBecomeOneLine(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{
		src("Schalotte", amount(1), "", "A"), src("Schalotten", amount(1.5), "", "B"),
		src("Rahm", amount(3), "dl", "A"), src("Vollrahm", amount(2), "dl", "B"),
	}, nil, nil, nil)
	got := []namedAmounts{}
	for _, l := range lines {
		got = append(got, namedAmounts{l.Name, amounts(l)})
	}
	same(t, got, []namedAmounts{{"Schalotte", []shopping.Part{p(3, "")}}, {"Rahm", []shopping.Part{p(5, "dl")}}})
}

func TestAliasGivesAUnitlessAmountItsUnit(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("Knoblauchzehe", amount(2), "", "A"), src("Knoblauch", amount(1), "clove", "B")}, nil, nil, nil)
	got := []namedAmounts{}
	for _, l := range lines {
		got = append(got, namedAmounts{l.Name, amounts(l)})
	}
	same(t, got, []namedAmounts{{"Knoblauch", []shopping.Part{p(3, "clove")}}})
}

func TestCountedAmountsRoundUpToWholeOnes(t *testing.T) {
	same(t, addUp([]shopping.Part{p(1.5, "bunch")}), []shopping.Part{p(2, "bunch")})
	same(t, addUp([]shopping.Part{p(0.5, "")}), []shopping.Part{p(1, "")})
	same(t, addUp([]shopping.Part{p(2.0000001, "")}), []shopping.Part{p(2, "")})
}

func TestSpoonfulsOrNoAmountStartAsProbablyAtHome(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{
		src("Muskatnuss", nil, "", "A"), src("Bratbutter", amount(0.75), "tbsp", "A"),
		src("Milch", amount(3), "dl", "A"), src("Milch", amount(3), "tbsp", "B"),
	}, nil, nil, nil)
	type staple struct {
		Name   string
		Staple bool
	}
	got := []staple{}
	for _, l := range lines {
		got = append(got, staple{l.Name, l.Staple})
	}
	same(t, got, []staple{{"Muskatnuss", true}, {"Bratbutter", true}, {"Milch", false}})
}

func TestAFreeItemIsNeverProbablyAtHome(t *testing.T) {
	lines := shopping.Combine(nil, []shopping.Extra{{"Muskatnuss", ""}}, nil, nil)
	if len(lines) != 1 || lines[0].Name != "Muskatnuss" || lines[0].Staple {
		t.Fatalf("lines = %+v", lines)
	}
}

func TestAFreeItemJoinsTheLineOfItsSynonym(t *testing.T) {
	lines := shopping.Combine([]shopping.Source{src("glatter Peterli", amount(1), "bunch", "A")}, []shopping.Extra{{"Petersilie", "2 Bund"}}, nil, nil)
	if len(lines) != 1 || lines[0].Name != "Petersilie" {
		t.Fatalf("lines = %+v", lines)
	}
	same(t, lines[0].Extras, []string{"2 Bund"})
}

func TestNamesThatDifferByANumberStayApart(t *testing.T) {
	var sources []shopping.Source
	for _, n := range []string{"Zutat 1", "Zutat 2", "Zutat 3"} {
		sources = append(sources, src(n, amount(1), "piece", "A"))
	}
	same(t, names(shopping.Combine(sources, nil, nil, nil)), []string{"Zutat 1", "Zutat 2", "Zutat 3"})
}

// AddUp holds an amount as an int where Python does (g, ml and pinch round with an int step), which shows in the version.
// Expected kinds from Python's add_up.
func TestAddUpIntsAsPythonHoldsThem(t *testing.T) {
	for _, c := range []struct {
		in   []shopping.Part
		want shopping.Part
	}{
		{[]shopping.Part{p(200, "g"), p(0.5, "kg")}, shopping.Part{Amount: 700, Unit: "g", IsInt: true}},
		{[]shopping.Part{p(3, "dl"), p(4, "dl")}, shopping.Part{Amount: 7, Unit: "dl"}},
		{[]shopping.Part{p(50, "ml"), p(20, "ml")}, shopping.Part{Amount: 70, Unit: "ml", IsInt: true}},
		{[]shopping.Part{p(0.3, "pinch")}, shopping.Part{Amount: 1, Unit: "pinch", IsInt: true}},
		{[]shopping.Part{p(2, "pinch")}, shopping.Part{Amount: 2, Unit: "pinch", IsInt: true}},
		{[]shopping.Part{p(800, "g"), p(0.5, "kg")}, shopping.Part{Amount: 1.3, Unit: "kg"}},
		{[]shopping.Part{p(5, "dl"), p(1, "l")}, shopping.Part{Amount: 1.5, Unit: "l"}},
	} {
		same(t, shopping.AddUp(c.in), []shopping.Part{c.want})
	}
}

// The list's version is Python's: the first 32 hex digits of the SHA-256 of json.dumps(lines, default=str, sort_keys=True),
// so a client that holds a version from one backend can send to the other. The literal comes from Python's real
// combine() with the lines _out builds (venv python): g and ml and pinch as ints, dl, tsp and counted as floats.
func TestVersionIsPythons(t *testing.T) {
	f := func(a float64) *float64 { return &a }
	g150 := 300.0 // scale(200.0, "g", 1.5)
	sources := []shopping.Source{
		src("Hörnli", &g150, "g", "A"), src("Hörnli", f(0.5), "kg", "B"), src("Milch", f(3), "dl", "A"), src("Milch", f(20), "ml", "B"),
		src("Pfeffer", f(0.3), "pinch", "A"), src("Salz", f(1.5), "tsp", "A"), src("Eier", f(1.5), "", "A"), src("Hefe", f(7), "g", "A"),
	}
	lines := shopping.Combine(sources, []shopping.Extra{{Name: "WC-Papier", Amount: "2 Pack"}}, []string{"Salz"}, nil)
	buys := make([]bool, len(lines))
	for i, l := range lines {
		buys[i] = !l.Staple
	}
	got, err := shopping.Version(lines, buys)
	if err != nil || got != "994c0fbaeba70bf3d53eef77a22640f1" {
		t.Fatalf("version = %q, %v", got, err)
	}
	if got, err := shopping.Version(nil, nil); err != nil || got != "4f53cda18c2baa0c0354bb5f9a3ecbe5" {
		t.Fatalf("empty version = %q, %v", got, err)
	}
}

// A parent's correction (names: an automatic name's key → what the family calls it) counts for every recipe that leads
// to that name, joins the line of its new name, and goes only one step.
func TestCorrectedNames(t *testing.T) {
	names := map[string]string{
		shopping.LineKey("Entrecôtes vom Rind"): "Rindfleisch", shopping.LineKey("Rindfleisch"): "Siedfleisch",
		shopping.LineKey("Butterflöckli"): "Butter",
	}
	lines := shopping.Combine([]shopping.Source{
		src("Entrecôtes vom Rind à je ca. 180 g", amount(4), "", "A"), src("Butterflöckli", nil, "", "A"),
		src("Butter", amount(50), "g", "B"), src("zarte Entrecôtes", amount(1), "", "B"),
	}, []shopping.Extra{{"Entrecôtes", "1 Pack"}}, nil, names)
	if len(lines) != 2 || lines[0].Name != "Rindfleisch" || lines[1].Name != "Butter" {
		t.Fatalf("lines %+v", lines)
	}
	beef, butter := lines[0], lines[1]
	same(t, amounts(beef), []shopping.Part{p(5, "")})
	same(t, beef.Extras, []string{"1 Pack"})
	same(t, beef.Origins, []shopping.Origin{{Key: shopping.LineKey("Entrecôtes"), Name: "Entrecôtes", Corrected: true}})
	same(t, butter.Origins, []shopping.Origin{
		{Key: shopping.LineKey("Butterflöckli"), Name: "Butterflöckli", Corrected: true}, {Key: shopping.LineKey("Butter"), Name: "Butter"},
	})
	if beef.Key != shopping.LineKey("Rindfleisch") {
		t.Errorf("key %q", beef.Key)
	}
}
