package api_test

// "Was habe ich?" (tests/test_use_up.py). Invented data.

import (
	"net/url"
	"reflect"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

// useUpRecipe is _recipe: a recipe whose ingredients have just names (and notes).
func useUpRecipe(t *testing.T, w *apitest.World, title string, notes map[string]string, names ...string) map[string]any {
	ingredients := []any{}
	for _, n := range names {
		ingredients = append(ingredients, fields{"amount": nil, "unit": nil, "name": n, "note": notes[n]})
	}
	return createRecipe(t, w, w.Admin, title, fields{"ingredients": ingredients})
}

func haveQuery(mode string, have ...string) string {
	values := url.Values{}
	for _, h := range have {
		values.Add("have", h)
	}
	if mode != "" {
		values.Set("mode", mode)
	}
	return values.Encode()
}

func useUpSearch(t *testing.T, w *apitest.World, as *apitest.Person, mode string, have ...string) []map[string]any {
	t.Helper()
	r := w.Get("/api/use-up?"+haveQuery(mode, have...), as)
	w.WantStatus(r, 200)
	return w.List(r)
}

func titlesIn(found []map[string]any) []string {
	titles := []string{}
	for _, r := range found {
		titles = append(titles, r["title"].(string))
	}
	return titles
}

func TestUseUpRanksByUsedThenMissingThenLongestAgo(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Kartoffeln", "Lauch", "Rahm")
	useUpRecipe(t, w, "B", nil, "Kartoffeln", "Lauch", "Tomaten", "Rüebli")
	c := useUpRecipe(t, w, "C", nil, "Kartoffeln", "Lauch")
	useUpRecipe(t, w, "D", nil, "Kartoffeln", "Lauch")
	useUpRecipe(t, w, "E", nil, "Hörnli")
	planEntry(t, w, w.Admin, "2026-10-01", "dinner", fields{"recipe_id": c["id"]})
	found := useUpSearch(t, w, w.Admin, "", "Kartoffeln", "Lauch", "Tomaten")
	if got := titlesIn(found); !reflect.DeepEqual(got, []string{"B", "D", "C", "A"}) {
		t.Fatalf("titles = %v (%v)", got, found)
	}
	if !reflect.DeepEqual(found[0]["used"], []any{"Kartoffeln", "Lauch", "Tomaten"}) || !reflect.DeepEqual(found[0]["missing"], []any{"Rüebli"}) {
		t.Fatalf("first = %v", found[0])
	}
	if found[2]["last_eaten"] != "2026-10-01" {
		t.Fatalf("third = %v", found[2])
	}
}

func TestCookNowAllowsTwoMissing(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Kartoffeln", "Salz", "Pfeffer", "Olivenöl")
	useUpRecipe(t, w, "B", nil, "Kartoffeln", "Rahm", "Käse")
	useUpRecipe(t, w, "C", nil, "Kartoffeln", "Rahm", "Käse", "Speck")
	found := useUpSearch(t, w, w.Admin, "cook_now", "Kartoffeln")
	if len(found) != 2 || found[0]["title"] != "A" || len(found[0]["missing"].([]any)) != 0 ||
		found[1]["title"] != "B" || !reflect.DeepEqual(found[1]["missing"], []any{"Rahm", "Käse"}) {
		t.Fatalf("found = %v", found)
	}
}

func TestOptionalNeverMissing(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", map[string]string{"Petersilie": "nach Belieben", "Schnittlauch": "optional"}, "Kartoffeln", "Petersilie", "Schnittlauch")
	if got := useUpSearch(t, w, w.Admin, "", "Kartoffeln")[0]["missing"]; len(got.([]any)) != 0 {
		t.Fatalf("missing = %v", got)
	}
}

func TestStaplesFollowTheSetting(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Kartoffeln", "Olivenöl")
	if got := useUpSearch(t, w, w.Admin, "", "Kartoffeln")[0]["missing"]; len(got.([]any)) != 0 {
		t.Fatalf("missing = %v", got)
	}
	w.Do("PATCH", "/api/settings", fields{"staples": []any{"Salz"}}, w.Admin)
	if got := useUpSearch(t, w, w.Admin, "", "Kartoffeln")[0]["missing"]; !reflect.DeepEqual(got, []any{"Olivenöl"}) {
		t.Fatalf("missing = %v", got)
	}
}

func TestTypedBasicCountsAsUsed(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "R", nil, "Salz", "Wasser")
	for _, mode := range []string{"use_up", "cook_now"} {
		if got := useUpSearch(t, w, w.Admin, mode, "Lauch"); len(got) != 0 {
			t.Fatalf("%s: %v", mode, got)
		}
	}
	found := useUpSearch(t, w, w.Admin, "", "Salz")
	if len(found) != 1 || found[0]["title"] != "R" || !reflect.DeepEqual(found[0]["used"], []any{"Salz"}) || len(found[0]["missing"].([]any)) != 0 {
		t.Fatalf("found = %v", found)
	}
}

func TestSynonymsAndRepeatsCountOnce(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Halbrahm")
	if got := useUpSearch(t, w, w.Admin, "", "Rahm", "Sahne", "Rahm")[0]["used"]; !reflect.DeepEqual(got, []any{"Rahm"}) {
		t.Fatalf("used = %v", got)
	}
}

func TestHaveLimits(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Lauch")
	if got := useUpSearch(t, w, w.Admin, "", " "); got == nil || len(got) != 0 {
		t.Fatalf("blank = %v", got)
	}
	if got := useUpSearch(t, w, w.Admin, ""); len(got) != 0 {
		t.Fatalf("none = %v", got)
	}
	var many []string
	for n := 0; n < 21; n++ {
		many = append(many, "x"+itoa(int64(n)))
	}
	w.WantStatus(w.Get("/api/use-up?"+haveQuery("", many...), w.Admin), 422)
	w.WantStatus(w.Get("/api/use-up?mode=other&have=Lauch", w.Admin), 422)
}

func TestUseUpDeletedRecipesNeverShow(t *testing.T) {
	w := newWorld(t)
	r := useUpRecipe(t, w, "A", nil, "Lauch")
	w.Do("DELETE", idPath(r, ""), nil, w.Admin)
	if got := useUpSearch(t, w, w.Admin, "", "Lauch"); len(got) != 0 {
		t.Fatalf("found = %v", got)
	}
}

func TestUseUpNeedsLogin(t *testing.T) {
	w := newWorld(t)
	w.WantStatus(w.Send("GET", "/api/use-up?have=Lauch", nil), 401)
	w.WantStatus(w.Send("GET", "/api/ingredient-names?q=la", nil), 401)
}

func TestChildMaySearch(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Lauch")
	if got := titlesIn(useUpSearch(t, w, w.Child("Lena"), "", "Lauch")); !reflect.DeepEqual(got, []string{"A"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestIngredientNames(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Kartoffeln", "Rahm")
	useUpRecipe(t, w, "B", nil, "kartoffeln", "Süsskartoffeln")
	names := func(q string) []string {
		var got []string
		w.Decode(w.Get("/api/ingredient-names?q="+url.QueryEscape(q), w.Admin), &got)
		return got
	}
	if got := names("kart"); !reflect.DeepEqual(got, []string{"Kartoffeln", "Süsskartoffeln"}) {
		t.Fatalf("names = %v", got)
	}
	if got := names(""); len(got) != 0 {
		t.Fatalf("names = %v", got)
	}
	// At most ten, those starting with the text first
	var many []any
	for n := 0; n < 12; n++ {
		many = append(many, fields{"name": "Kraut " + twoDigits(n)})
	}
	createRecipe(t, w, w.Admin, "C", fields{"ingredients": many})
	if got := names("kraut"); len(got) != 10 || got[0] != "Kraut 00" {
		t.Fatalf("names = %v", got)
	}
}

func TestMissingNamedOnce(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Kartoffeln", "Butter", "butter", "Zwiebel", "Zwiebeln")
	found := useUpSearch(t, w, w.Admin, "cook_now", "Kartoffeln")
	if !reflect.DeepEqual(found[0]["missing"], []any{"Butter", "Zwiebel"}) {
		t.Fatalf("missing = %v", found[0]["missing"])
	}
}

func TestABasicWithSomethingElseIsMissing(t *testing.T) {
	w := newWorld(t)
	useUpRecipe(t, w, "A", nil, "Kartoffeln", "Zitronensaft und Salz")
	if got := useUpSearch(t, w, w.Admin, "", "Kartoffeln")[0]["missing"]; !reflect.DeepEqual(got, []any{"Zitronensaft und Salz"}) {
		t.Fatalf("missing = %v", got)
	}
}
