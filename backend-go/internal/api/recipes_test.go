package api_test

// The recipe collection (tests/test_recipes.py, test_ratings.py and the API half of test_scaling.py). Invented data.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

func TestCreateAndRead(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle, fields{
		"tags": []any{"vegi"},
		"ingredients": []any{
			fields{"group": "Teig", "amount": 250, "unit": "g", "name": "Mehl"},
			fields{"amount": nil, "unit": nil, "name": "Salz", "note": "nach Belieben"},
		},
	})
	got := w.JSON(w.Get(idPath(r, ""), w.Admin))
	if !sameList(ingredientNames(got), []string{"Mehl", "Salz"}) {
		t.Fatalf("ingredients = %v", got["ingredients"])
	}
	ingredients := got["ingredients"].([]any)
	if ingredients[0].(map[string]any)["group"] != "Teig" || ingredients[1].(map[string]any)["note"] != "nach Belieben" {
		t.Fatalf("ingredients = %v", ingredients)
	}
	if got["created_by_name"] != "Admin" || got["deleted"] != false || got["source_kind"] != "manual" {
		t.Fatalf("recipe = %v", got)
	}
	if got["servings"] != 4.0 || got["servings_unit"] != nil || !sameList(strs(got["steps"]), []string{"Kochen"}) {
		t.Fatalf("recipe = %v", got)
	}
}

func TestChildCreatesAndEdits(t *testing.T) {
	w := apitest.New(t)
	kid := w.Child("Lena")
	r := createRecipe(t, w, kid, "Pancakes")
	if r["created_by_name"] != "Lena" {
		t.Fatalf("created_by_name = %v", r["created_by_name"])
	}
	put := w.Do("PUT", idPath(r, ""), recipeBody("Pancakes mit Sirup"), kid)
	w.WantStatus(put, 200)
	if w.JSON(put)["title"] != "Pancakes mit Sirup" {
		t.Fatalf("put = %s", w.Body(put))
	}
}

func TestUnknownUnit(t *testing.T) {
	w := apitest.New(t)
	body := recipeBody(defaultTitle, fields{"ingredients": []any{fields{"amount": 1, "unit": "cups", "name": "Milch"}}})
	r := w.Do("POST", "/api/recipes", body, w.Admin)
	if r.StatusCode != 422 || !strings.Contains(string(w.Body(r)), "unknown_unit") {
		t.Fatalf("got %d %s", r.StatusCode, w.Body(r))
	}
}

func TestServingsMustBePositive(t *testing.T) {
	w := apitest.New(t)
	for _, servings := range []int{0, -1, 101} {
		r := w.Do("POST", "/api/recipes", recipeBody(defaultTitle, fields{"servings": servings}), w.Admin)
		if r.StatusCode != 422 {
			t.Errorf("servings %d: %d %s", servings, r.StatusCode, w.Body(r))
		}
	}
}

func TestBlankTitleRefused(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Do("POST", "/api/recipes", recipeBody("  "), w.Admin), 422)
}

func TestPutReplacesIngredients(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle, fields{"ingredients": []any{fields{"name": "A"}, fields{"name": "B"}}})
	w.Do("PUT", idPath(r, ""), recipeBody(defaultTitle, fields{"ingredients": []any{fields{"name": "C"}}}), w.Admin)
	got := w.JSON(w.Get(idPath(r, ""), w.Admin))
	if !sameList(ingredientNames(got), []string{"C"}) {
		t.Fatalf("ingredients = %v", got["ingredients"])
	}
}

func TestListSortedAndSearch(t *testing.T) {
	w := apitest.New(t)
	createRecipe(t, w, w.Admin, "Zürcher Geschnetzeltes", fields{"tags": []any{"Fleisch"}})
	createRecipe(t, w, w.Admin, "älplermagronen")
	createRecipe(t, w, w.Admin, "Risotto", fields{"ingredients": []any{fields{"amount": 300, "unit": "g", "name": "Arborio-Reis"}}})

	titles := func(query string) []string { return titlesOf(w, w.Get("/api/recipes"+query, w.Admin)) }
	for query, want := range map[string][]string{
		"":             {"älplermagronen", "Risotto", "Zürcher Geschnetzeltes"},
		"?q=reis":      {"Risotto"},
		"?q=fleisch":   {"Zürcher Geschnetzeltes"},
		"?q=ZÜRCHER":   {"Zürcher Geschnetzeltes"},
		"?tag=FLEISCH": {"Zürcher Geschnetzeltes"},
	} {
		if got := titles(query); !sameList(got, want) {
			t.Errorf("titles(%q) = %v, want %v", query, got, want)
		}
	}
}

func TestTagsMergeCase(t *testing.T) {
	w := apitest.New(t)
	createRecipe(t, w, w.Admin, "A", fields{"tags": []any{"Vegi", " vegi ", ""}})
	b := createRecipe(t, w, w.Admin, "B", fields{"tags": []any{"VEGI", "schnell"}})
	if !sameList(strs(b["tags"]), []string{"Vegi", "schnell"}) {
		t.Fatalf("tags = %v", b["tags"])
	}
	got := w.List(w.Get("/api/tags", w.Admin))
	if len(got) != 2 || got[0]["name"] != "schnell" || got[0]["count"] != 1.0 || got[1]["name"] != "Vegi" || got[1]["count"] != 2.0 {
		t.Fatalf("tags = %v", got)
	}
}

func TestOnlyParentsDelete(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	kid := w.Child("Lena")
	w.WantError(w.Do("DELETE", idPath(r, ""), nil, kid), 403, "parents_only")
	w.WantStatus(w.Do("DELETE", idPath(r, ""), nil, w.Admin), 204)
}

func TestDeletedRecipeReadableButHidden(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, "Weg", fields{"tags": []any{"x"}})
	w.Do("DELETE", idPath(r, ""), nil, w.Admin)
	got := w.Get(idPath(r, ""), w.Admin)
	w.WantStatus(got, 200)
	if w.JSON(got)["deleted"] != true {
		t.Fatalf("recipe = %s", w.Body(got))
	}
	if list := w.List(w.Get("/api/recipes?q=weg", w.Admin)); len(list) != 0 {
		t.Fatalf("list = %v", list)
	}
	if tags := w.List(w.Get("/api/tags", w.Admin)); len(tags) != 0 {
		t.Fatalf("tags = %v", tags)
	}
	w.WantStatus(w.Do("PUT", idPath(r, ""), recipeBody("Weg"), w.Admin), 404)
}

func TestMissingRecipe(t *testing.T) {
	w := apitest.New(t)
	w.WantError(w.Get("/api/recipes/999", w.Admin), 404, "recipe_not_found")
}

// (test_recipes.py test_needs_login; settings_test.go has the name)
func TestRecipesNeedLogin(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Get("/api/recipes", nil), 401)
}

func TestUnits(t *testing.T) {
	w := apitest.New(t)
	got := strs(any(toAnyList(w.Get("/api/units", w.Admin), w)))
	if len(got) < 3 || !sameList(got[:3], []string{"g", "kg", "ml"}) {
		t.Fatalf("units = %v", got)
	}
}

func toAnyList(r *http.Response, w *apitest.World) []any {
	var l []any
	w.Decode(r, &l)
	return l
}

func TestRecipeSurvivesCreatorDeletion(t *testing.T) {
	w := apitest.New(t)
	lena := w.Child("Lena")
	r := createRecipe(t, w, lena, defaultTitle)
	w.RemoveFromHub(lena)
	w.Get("/api/users", w.Admin)
	w.Do("DELETE", "/api/users/"+itoa(lena.ID), nil, w.Admin)
	if got := w.JSON(w.Get(idPath(r, ""), w.Admin))["created_by_name"]; got != nil {
		t.Fatalf("created_by_name = %v", got)
	}
}

func TestPeopleAsYieldUnitMeansPeople(t *testing.T) {
	w := apitest.New(t)
	for _, word := range []string{"Personen", "personen ", "Pers.", "Portionen", "Portion", "people", "servings", "Person"} {
		r := createRecipe(t, w, w.Admin, defaultTitle, fields{"servings": 2, "servings_unit": word})
		if r["servings_unit"] != nil {
			t.Errorf("%q: servings_unit = %v", word, r["servings_unit"])
		}
	}
}

func TestSourceUrlMustBeWeb(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Do("POST", "/api/recipes", recipeBody(defaultTitle, fields{"source_url": "javascript:alert(1)"}), w.Admin), 422)
	ok := createRecipe(t, w, w.Admin, defaultTitle, fields{"source_url": "https://www.swissmilk.ch/de/rezepte/"})
	if ok["source_url"] != "https://www.swissmilk.ch/de/rezepte/" {
		t.Fatalf("source_url = %v", ok["source_url"])
	}
}

func TestSourceCanBeAText(t *testing.T) {
	w := apitest.New(t)
	for _, text := range []string{"Betty Bossi Kochbuch, S. 42", "Risotto-Packung Migros", "Oma: Notizbuch"} {
		if got := createRecipe(t, w, w.Admin, defaultTitle, fields{"source_url": " " + text + " "})["source_url"]; got != text {
			t.Errorf("source_url = %v, want %q", got, text)
		}
	}
	for _, address := range []string{"javascript:alert(1)", "file:///etc/passwd", "data:text/html,x"} {
		r := w.Do("POST", "/api/recipes", recipeBody(defaultTitle, fields{"source_url": address}), w.Admin)
		if r.StatusCode != 422 || !strings.Contains(string(w.Body(r)), "not_a_web_link") {
			t.Errorf("%s: %d %s", address, r.StatusCode, w.Body(r))
		}
	}
}

func TestSearchIgnoresAccents(t *testing.T) {
	w := apitest.New(t)
	createRecipe(t, w, w.Admin, "Älplermagronen", fields{"tags": []any{"Käse"}})
	for _, q := range []string{"alplermagronen", "kase", "ÄLPLER"} {
		if got := titlesOf(w, w.Get("/api/recipes?q="+q, w.Admin)); !sameList(got, []string{"Älplermagronen"}) {
			t.Errorf("q=%s: %v", q, got)
		}
	}
	if n := len(w.List(w.Get("/api/recipes?tag=kase", w.Admin))); n != 1 {
		t.Errorf("tag=kase: %d recipes", n)
	}
}

func TestCategoriesSavedInOrder(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle, fields{"categories": []any{"snack", "main", "main"}})
	if !sameList(strs(r["categories"]), []string{"main", "snack"}) {
		t.Fatalf("categories = %v", r["categories"])
	}
	got := w.JSON(w.Get(idPath(r, ""), w.Admin))
	if !sameList(strs(got["categories"]), []string{"main", "snack"}) {
		t.Fatalf("categories = %v", got["categories"])
	}
}

func TestNoCategoriesByDefault(t *testing.T) {
	w := apitest.New(t)
	if got := createRecipe(t, w, w.Admin, defaultTitle)["categories"]; len(got.([]any)) != 0 {
		t.Fatalf("categories = %v", got)
	}
}

func TestUnknownCategoryRejected(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Do("POST", "/api/recipes", recipeBody(defaultTitle, fields{"categories": []any{"pizza"}}), w.Admin), 422)
}

func TestFilterByCategory(t *testing.T) {
	w := apitest.New(t)
	createRecipe(t, w, w.Admin, "Lasagne", fields{"categories": []any{"main"}})
	createRecipe(t, w, w.Admin, "Mousse", fields{"categories": []any{"dessert"}})
	createRecipe(t, w, w.Admin, "Ohne")

	titles := func(category string) []string {
		r := w.Get("/api/recipes?category="+category, w.Admin)
		w.WantStatus(r, 200)
		return titlesOf(w, r)
	}
	for category, want := range map[string][]string{
		"main": {"Lasagne"}, "none": {"Ohne"}, "": {"Lasagne", "Mousse", "Ohne"},
	} {
		if got := titles(category); !sameList(got, want) {
			t.Errorf("category=%q: %v, want %v", category, got, want)
		}
	}
	w.WantStatus(w.Get("/api/recipes?category=pizza", w.Admin), 422)
}

func TestUnknownStoredKeyIsDropped(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle, fields{"categories": []any{"main"}})
	id := int64(r["id"].(float64))
	w.Exec(`UPDATE recipes SET categories = '["gone", "main"]' WHERE id = ?`, id)
	got := w.JSON(w.Get(idPath(r, ""), w.Admin))
	if !sameList(strs(got["categories"]), []string{"main"}) {
		t.Fatalf("categories = %v", got["categories"])
	}
	w.WantStatus(w.Do("PUT", idPath(r, ""), recipeBody(defaultTitle, fields{"categories": got["categories"]}), w.Admin), 200)
	onlyGone := createRecipe(t, w, w.Admin, "Nur weg")
	w.Exec(`UPDATE recipes SET categories = '["gone"]' WHERE id = ?`, int64(onlyGone["id"].(float64)))
	if got := titlesOf(w, w.Get("/api/recipes?category=none", w.Admin)); !contains(got, "Nur weg") {
		t.Fatalf("none: %v", got)
	}
}

// test_ratings.py

func rate(w *apitest.World, as *apitest.Person, r map[string]any, stars any) *http.Response {
	return w.Do("PUT", idPath(r, "/rating"), fields{"stars": stars}, as)
}

func TestRateAndChange(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	rate(w, w.Admin, r, 5)
	got := w.JSON(rate(w, w.Admin, r, 3))
	if got["my_rating"] != 3.0 || got["rating_avg"] != 3.0 || got["rating_count"] != 1.0 {
		t.Fatalf("recipe = %v", got)
	}
}

func TestAverageAndPerPerson(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	lena := w.Child("Lena")
	rate(w, w.Admin, r, 3)
	got := w.JSON(rate(w, lena, r, 5))
	if got["rating_avg"] != 4.0 {
		t.Fatalf("rating_avg = %v", got["rating_avg"])
	}
	ratings := got["ratings"].([]any)
	if len(ratings) != 2 {
		t.Fatalf("ratings = %v", ratings)
	}
	for i, want := range []struct {
		name  string
		stars float64
	}{{"Admin", 3}, {"Lena", 5}} {
		x := ratings[i].(map[string]any)
		if x["name"] != want.name || x["stars"] != want.stars {
			t.Errorf("ratings[%d] = %v", i, x)
		}
	}
	summary := w.List(w.Get("/api/recipes", w.Admin))[0]
	if summary["rating_avg"] != 4.0 || summary["my_rating"] != 3.0 {
		t.Fatalf("summary = %v", summary)
	}
}

func TestRemoveRating(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	rate(w, w.Admin, r, 4)
	got := w.JSON(rate(w, w.Admin, r, nil))
	if got["my_rating"] != nil || got["rating_avg"] != nil || got["rating_count"] != 0.0 {
		t.Fatalf("recipe = %v", got)
	}
}

func TestStarsRange(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	w.WantStatus(rate(w, w.Admin, r, 0), 422)
	w.WantStatus(rate(w, w.Admin, r, 6), 422)
}

func TestCannotRateDeleted(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	w.Do("DELETE", idPath(r, ""), nil, w.Admin)
	w.WantStatus(rate(w, w.Admin, r, 4), 404)
}

func TestFavorites(t *testing.T) {
	w := apitest.New(t)
	mine := createRecipe(t, w, w.Admin, "Meins")
	theirs := createRecipe(t, w, w.Admin, "Lenas")
	createRecipe(t, w, w.Admin, "Niemand")
	kid := w.Child("Lena")
	favorite := func(r map[string]any, as *apitest.Person, on bool) map[string]any {
		return w.JSON(w.Do("PUT", idPath(r, "/favorite"), fields{"favorite": on}, as))
	}
	on := favorite(mine, w.Admin, true)
	if on["my_favorite"] != true || on["favorite_count"] != 1.0 {
		t.Fatalf("on = %v", on)
	}
	favorite(theirs, kid, true)

	titles := func(query string) []string {
		return titlesOf(w, w.Get("/api/recipes?favorites="+query, w.Admin))
	}
	if got := titles("mine"); !sameList(got, []string{"Meins"}) {
		t.Errorf("mine = %v", got)
	}
	if got := titles("any"); !sameList(got, []string{"Lenas", "Meins"}) {
		t.Errorf("any = %v", got)
	}
	off := favorite(mine, w.Admin, false)
	if off["my_favorite"] != false || off["favorite_count"] != 0.0 {
		t.Fatalf("off = %v", off)
	}
	// Twice the same is fine
	w.WantStatus(w.Do("PUT", idPath(mine, "/favorite"), fields{"favorite": false}, w.Admin), 200)
}

func TestDeletingUserRemovesTheirVotes(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	kid := w.Child("Lena")
	rate(w, kid, r, 2)
	w.Do("PUT", idPath(r, "/favorite"), fields{"favorite": true}, kid)
	// Only someone the family hub no longer lists is deleted here
	w.RemoveFromHub(kid)
	w.Get("/api/users", w.Admin)
	w.WantStatus(w.Do("DELETE", "/api/users/"+itoa(kid.ID), nil, w.Admin), 204)
	got := w.JSON(w.Get(idPath(r, ""), w.Admin))
	if got["rating_count"] != 0.0 || got["favorite_count"] != 0.0 {
		t.Fatalf("recipe = %v", got)
	}
}

// test_scaling.py, the API half

func scalingRecipe(t *testing.T, w *apitest.World, more ...fields) map[string]any {
	return createRecipe(t, w, w.Admin, defaultTitle, append([]fields{{
		"ingredients": []any{
			fields{"amount": 400, "unit": "g", "name": "Hörnli"}, fields{"amount": 3, "name": "Eier"}, fields{"name": "Salz"},
		},
	}}, more...)...)
}

func amounts(got map[string]any, key string) []any {
	var out []any
	for _, i := range got["ingredients"].([]any) {
		out = append(out, i.(map[string]any)[key])
	}
	return out
}

func TestApiScalesForPeople(t *testing.T) {
	w := apitest.New(t)
	r := scalingRecipe(t, w)
	got := w.JSON(w.Get(idPath(r, "?people=2"), w.Admin))
	scaled, plain := amounts(got, "scaled_amount"), amounts(got, "amount")
	if scaled[0] != 200.0 || scaled[1] != 1.5 || scaled[2] != nil {
		t.Errorf("scaled_amount = %v", scaled)
	}
	if plain[0] != 400.0 || plain[1] != 3.0 || plain[2] != nil {
		t.Errorf("amount = %v", plain)
	}
	if got["factor"] != 0.5 || got["people"] != 2.0 {
		t.Errorf("factor %v, people %v", got["factor"], got["people"])
	}
}

func TestApiWithoutPeopleIsUnscaled(t *testing.T) {
	w := apitest.New(t)
	r := scalingRecipe(t, w)
	got := w.JSON(w.Get(idPath(r, ""), w.Admin))
	if got["factor"] != 1.0 || got["people"] != nil || amounts(got, "scaled_amount")[0] != 400.0 {
		t.Fatalf("recipe = %v", got)
	}
}

func TestApiOtherYieldUsesFamilySize(t *testing.T) {
	w := apitest.New(t)
	r := scalingRecipe(t, w, fields{"servings": 1, "servings_unit": "Blech"})
	got := w.JSON(w.Get(idPath(r, "?people=2"), w.Admin))
	if got["factor"] != 0.5 {
		t.Fatalf("factor = %v", got["factor"])
	}
}

func TestApiPeopleRange(t *testing.T) {
	w := apitest.New(t)
	r := scalingRecipe(t, w)
	// NaN passes "over 0" and "up to 100" in Go (every comparison is false), and would break the answer's JSON
	for _, people := range []string{"0", "101", "-1", "x", "nan", "NaN", "inf", "-inf", "+Inf", "Infinity", "1e999"} {
		if got := w.Get(idPath(r, "?people="+people), w.Admin); got.StatusCode != 422 {
			t.Errorf("people=%s: %d %s", people, got.StatusCode, w.Body(got))
		}
	}
}
