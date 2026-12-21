package api_test

// The suggestion panel's tabs (tests/test_suggestions.py). Invented data.

import (
	"net/url"
	"reflect"
	"sort"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

func favorite(w *apitest.World, as *apitest.Person, r map[string]any) {
	w.Do("PUT", idPath(r, "/favorite"), fields{"favorite": true}, as)
}

func suggestionTitles(t *testing.T, w *apitest.World, tab string, extra ...string) []string {
	t.Helper()
	path := "/api/suggestions?tab=" + tab
	for _, e := range extra {
		path += "&" + e
	}
	r := w.Get(path, w.Admin)
	w.WantStatus(r, 200)
	return titlesIn(w.List(r))
}

func TestFavoritesBestRatedFirst(t *testing.T) {
	w := newWorld(t)
	kid := w.Child("Lena")
	good := createRecipe(t, w, w.Admin, "Gut")
	okay := createRecipe(t, w, w.Admin, "Okay")
	unrated := createRecipe(t, w, w.Admin, "Unbewertet")
	createRecipe(t, w, w.Admin, "Kein Favorit")
	favorite(w, w.Admin, okay)
	favorite(w, kid, good)
	favorite(w, kid, unrated)
	rate(w, w.Admin, good, 5)
	rate(w, w.Admin, okay, 3)
	if got := suggestionTitles(t, w, "favorites"); !reflect.DeepEqual(got, []string{"Gut", "Okay", "Unbewertet"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestLongAgo(t *testing.T) {
	w := newWorld(t)
	old := createRecipe(t, w, w.Admin, "Alt")
	recent := createRecipe(t, w, w.Admin, "Neulich")
	bad := createRecipe(t, w, w.Admin, "Schlecht")
	unrated := createRecipe(t, w, w.Admin, "Unbewertet")
	createRecipe(t, w, w.Admin, "Nie gegessen")
	planEntry(t, w, w.Admin, "2026-08-01", "dinner", fields{"recipe_id": old["id"]})
	planEntry(t, w, w.Admin, "2026-10-20", "dinner", fields{"recipe_id": recent["id"]})
	planEntry(t, w, w.Admin, "2026-07-01", "dinner", fields{"recipe_id": bad["id"]})
	planEntry(t, w, w.Admin, "2026-09-01", "dinner", fields{"recipe_id": unrated["id"]})
	rate(w, w.Admin, bad, 2)
	rate(w, w.Admin, old, 4)
	if got := suggestionTitles(t, w, "long_ago"); !reflect.DeepEqual(got, []string{"Alt", "Unbewertet", "Neulich"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestNew(t *testing.T) {
	w := newWorld(t)
	createRecipe(t, w, w.Admin, "Erstes")
	createRecipe(t, w, w.Admin, "Zweites")
	eaten := createRecipe(t, w, w.Admin, "Gegessen")
	planEntry(t, w, w.Admin, "2026-10-20", "dinner", fields{"recipe_id": eaten["id"]})
	planned := createRecipe(t, w, w.Admin, "Erst geplant")
	planEntry(t, w, w.Admin, "2026-11-02", "dinner", fields{"recipe_id": planned["id"]})
	if got := suggestionTitles(t, w, "new"); !reflect.DeepEqual(got, []string{"Erst geplant", "Zweites", "Erstes"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestAgain(t *testing.T) {
	w := newWorld(t)
	skipped := createRecipe(t, w, w.Admin, "Ausgelassen")
	replanned := createRecipe(t, w, w.Admin, "Neu geplant")
	createRecipe(t, w, w.Admin, "Gegessen")
	for _, r := range []map[string]any{skipped, replanned} {
		entry := planEntry(t, w, w.Admin, "2026-10-21", "dinner", fields{"recipe_id": r["id"]})
		w.Do("PATCH", entryPath(entry), fields{"eaten": false}, w.Admin)
	}
	planEntry(t, w, w.Admin, "2026-11-03", "dinner", fields{"recipe_id": replanned["id"]})
	if got := suggestionTitles(t, w, "again"); !reflect.DeepEqual(got, []string{"Ausgelassen"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestDeletedNeverSuggested(t *testing.T) {
	w := newWorld(t)
	gone := createRecipe(t, w, w.Admin, "Weg")
	favorite(w, w.Admin, gone)
	planEntry(t, w, w.Admin, "2026-09-01", "dinner", fields{"recipe_id": gone["id"]})
	w.Do("DELETE", idPath(gone, ""), nil, w.Admin)
	for _, tab := range []string{"favorites", "long_ago", "new", "again"} {
		if got := suggestionTitles(t, w, tab); len(got) != 0 {
			t.Errorf("%s: %v", tab, got)
		}
	}
}

func TestSuggestionsSearchNarrows(t *testing.T) {
	w := newWorld(t)
	for _, title := range []string{"Risotto", "Rösti"} {
		favorite(w, w.Admin, createRecipe(t, w, w.Admin, title))
	}
	if got := suggestionTitles(t, w, "favorites", "q=risot"); !reflect.DeepEqual(got, []string{"Risotto"}) {
		t.Fatalf("titles = %v", got)
	}
	if got := suggestionTitles(t, w, "favorites", "q="+url.QueryEscape("rosti")); !reflect.DeepEqual(got, []string{"Rösti"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestSummaryHasStats(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, "Alt")
	planEntry(t, w, w.Admin, "2026-08-01", "dinner", fields{"recipe_id": r["id"]})
	got := w.List(w.Get("/api/suggestions?tab=long_ago", w.Admin))[0]
	if got["last_eaten"] != "2026-08-01" || got["times_eaten"] != 1.0 {
		t.Fatalf("got %v", got)
	}
}

func TestUnknownTab(t *testing.T) {
	w := newWorld(t)
	w.WantStatus(w.Get("/api/suggestions?tab=random", w.Admin), 422)
	w.WantStatus(w.Get("/api/suggestions", w.Admin), 422)
	w.WantStatus(w.Send("GET", "/api/suggestions?tab=new", nil), 401)
}

func TestSlotRanksFittingFirst(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		title      string
		categories []any
	}{
		{"Kuchen", []any{"baking"}}, {"Ohne", []any{}}, {"Beilage", []any{"side"}}, {"Lasagne", []any{"main"}}, {"Suppe", []any{"soup"}},
	} {
		createRecipe(t, w, w.Admin, c.title, fields{"categories": c.categories})
	}
	if got := suggestionTitles(t, w, "new"); !reflect.DeepEqual(got, []string{"Suppe", "Lasagne", "Beilage", "Ohne", "Kuchen"}) {
		t.Fatalf("titles = %v", got)
	}
	if got := suggestionTitles(t, w, "new", "slot=snack"); !reflect.DeepEqual(got, []string{"Kuchen", "Beilage", "Ohne", "Suppe", "Lasagne"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestSlotKeepsTabOrderInsideGroups(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		title, category string
		stars           int
	}{{"Main5", "main", 5}, {"Main3", "main", 3}, {"Baking4", "baking", 4}} {
		r := createRecipe(t, w, w.Admin, c.title, fields{"categories": []any{c.category}})
		favorite(w, w.Admin, r)
		rate(w, w.Admin, r, c.stars)
	}
	if got := suggestionTitles(t, w, "favorites"); !reflect.DeepEqual(got, []string{"Main5", "Baking4", "Main3"}) {
		t.Fatalf("titles = %v", got)
	}
	if got := suggestionTitles(t, w, "favorites", "slot=dinner"); !reflect.DeepEqual(got, []string{"Main5", "Main3", "Baking4"}) {
		t.Fatalf("titles = %v", got)
	}
}

func TestLimitAfterGrouping(t *testing.T) {
	w := newWorld(t)
	createRecipe(t, w, w.Admin, "Lasagne", fields{"categories": []any{"main"}})
	for n := 0; n < 3; n++ {
		createRecipe(t, w, w.Admin, "Kuchen "+itoa(int64(n)), fields{"categories": []any{"baking"}})
	}
	if got := suggestionTitles(t, w, "new", "slot=dinner", "limit=1"); !reflect.DeepEqual(got, []string{"Lasagne"}) {
		t.Fatalf("titles = %v", got)
	}
	w.WantStatus(w.Get("/api/suggestions?tab=new&limit=0", w.Admin), 422)
	w.WantStatus(w.Get("/api/suggestions?tab=new&limit=201", w.Admin), 422)
}

func TestSlotNeverHides(t *testing.T) {
	w := newWorld(t)
	createRecipe(t, w, w.Admin, "Lasagne", fields{"categories": []any{"main"}})
	createRecipe(t, w, w.Admin, "Zopf", fields{"categories": []any{"breakfast"}})
	createRecipe(t, w, w.Admin, "Ohne")
	a, b := suggestionTitles(t, w, "new", "slot=breakfast"), suggestionTitles(t, w, "new")
	sort.Strings(a)
	sort.Strings(b)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("%v != %v", a, b)
	}
}

func TestBadSlot(t *testing.T) {
	w := newWorld(t)
	w.WantStatus(w.Get("/api/suggestions?tab=new&slot=brunch", w.Admin), 422)
}
