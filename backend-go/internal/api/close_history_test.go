package api_test

// Eaten, closing a week and the history (tests/test_close_history.py). Invented data.

import (
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"reflect"
	"strings"
	"testing"
)

func recipeNow(w *apitest.World, id any) map[string]any {
	return w.JSON(w.Get("/api/recipes/"+itoa(int64(id.(float64))), w.Admin))
}

func TestLastEatenAndTimes(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-20", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-10-25", "dinner", fields{"recipe_id": r["id"]})
	got := recipeNow(w, r["id"])
	if got["last_eaten"] != "2026-10-25" || got["times_eaten"] != 2.0 {
		t.Fatalf("got %v", got)
	}
	listed := w.List(w.Get("/api/recipes", w.Admin))[0]
	if listed["last_eaten"] != "2026-10-25" || listed["times_eaten"] != 2.0 {
		t.Fatalf("listed %v", listed)
	}
}

func TestTodayAndFutureNotEatenYet(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-30", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-11-02", "dinner", fields{"recipe_id": r["id"]})
	if got := recipeNow(w, r["id"]); got["last_eaten"] != nil || got["times_eaten"] != 0.0 {
		t.Fatalf("got %v", got)
	}
}

func TestNotEatenDoesntCount(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	entry := planEntry(t, w, w.Admin, "2026-10-25", "dinner", fields{"recipe_id": r["id"]})
	w.Do("PATCH", entryPath(entry), fields{"eaten": false}, w.Admin)
	if got := recipeNow(w, r["id"]); got["times_eaten"] != 0.0 {
		t.Fatalf("got %v", got)
	}
}

func TestCloseOnlyWhenOver(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-25", "dinner", fields{"recipe_id": r["id"]})
	setToday(w, "2026-10-29")
	w.WantError(w.Do("POST", "/api/plan/close", fields{"start": "2026-10-24"}, w.Admin), 400, "week_not_over")
	// On its last day (Friday, the planning session) the week can be closed
	setToday(w, "2026-10-30")
	closed := w.Do("POST", "/api/plan/close", fields{"start": "2026-10-27"}, w.Admin)
	w.WantStatus(closed, 200)
	if got := w.JSON(closed); got["closed"] != true || got["start"] != "2026-10-24" {
		t.Fatalf("got %v", got)
	}
	w.WantStatus(w.Do("POST", "/api/plan/close", fields{"start": "2026-10-24"}, w.Admin), 200)
}

func TestFridayOffersClosingTheWeekEndingToday(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-26", "dinner", fields{"recipe_id": r["id"]})
	// Friday 30.10: the planner opens on 31.10, and the week ending today waits to be closed
	got := week(w, w.Admin, "/api/plan")
	if got["start"] != "2026-10-31" || got["previous_needs_closing"] != true {
		t.Fatalf("got %v", got)
	}
}

func TestPreviousNeedsClosing(t *testing.T) {
	w := newWorld(t)
	setToday(w, "2026-10-31")
	r := createRecipe(t, w, w.Admin, defaultTitle)
	needs := func() any { return week(w, w.Admin, "/api/plan?start=2026-10-31")["previous_needs_closing"] }
	planEntry(t, w, w.Admin, "2026-10-26", "dinner", fields{"note": "Nur Notiz"})
	if needs() != false {
		t.Fatal("a note needs no closing")
	}
	planEntry(t, w, w.Admin, "2026-10-25", "dinner", fields{"recipe_id": r["id"]})
	if needs() != true {
		t.Fatal("a recipe needs closing")
	}
	w.Do("POST", "/api/plan/close", fields{"start": "2026-10-24"}, w.Admin)
	if needs() != false {
		t.Fatal("closed")
	}
}

func TestChangingWeekStartKeepsEverything(t *testing.T) {
	w := newWorld(t)
	setToday(w, "2026-11-02")
	for day := 24; day < 31; day++ {
		planEntry(t, w, w.Admin, "2026-10-"+itoa(int64(day)), "dinner", fields{"note": "Tag " + itoa(int64(day))})
	}
	planEntry(t, w, w.Admin, "2026-11-01", "dinner", fields{"note": "Sonntag"})
	w.Do("POST", "/api/plan/close", fields{"start": "2026-10-24"}, w.Admin)
	w.Do("PATCH", "/api/settings", fields{"week_start": 0}, w.Admin)
	got := week(w, w.Admin, "/api/plan?start=2026-10-26")
	if got["start"] != "2026-10-26" {
		t.Fatalf("got %v", got)
	}
	want := []string{"Tag 26", "Tag 27", "Tag 28", "Tag 29", "Tag 30", "Sonntag"}
	if notes := notesOf(got); !reflect.DeepEqual(notes, want) || got["closed"] != false {
		t.Fatalf("notes %v closed %v", notes, got["closed"])
	}
	if notes := notesOf(week(w, w.Admin, "/api/plan?start=2026-10-19")); !reflect.DeepEqual(notes, []string{"Tag 24", "Tag 25"}) {
		t.Fatalf("before: %v", notes)
	}
}

func notesOf(week map[string]any) []string {
	notes := []string{}
	for _, e := range week["entries"].([]any) {
		notes = append(notes, e.(map[string]any)["note"].(string))
	}
	return notes
}

func startsOf(weeks []map[string]any) []string {
	starts := []string{}
	for _, week := range weeks {
		starts = append(starts, week["start"].(string))
	}
	return starts
}

func TestHistory(t *testing.T) {
	w := newWorld(t)
	setToday(w, "2026-11-02")
	planEntry(t, w, w.Admin, "2026-10-10", "dinner", fields{"note": "Alt"})
	planEntry(t, w, w.Admin, "2026-10-25", "dinner", fields{"note": "Letzte"})
	weeks := w.List(w.Get("/api/plan/history?before=2026-10-31&weeks=8", w.Admin))
	if got := startsOf(weeks); !reflect.DeepEqual(got, []string{"2026-10-24", "2026-10-10"}) {
		t.Fatalf("starts = %v", got)
	}
	if got := startsOf(w.List(w.Get("/api/plan/history?before=2026-10-31&weeks=1", w.Admin))); !reflect.DeepEqual(got, []string{"2026-10-24"}) {
		t.Fatalf("starts = %v", got)
	}
	if def := w.List(w.Get("/api/plan/history", w.Admin)); def[0]["start"] != "2026-10-24" {
		t.Fatalf("default = %v", def)
	}
	w.WantStatus(w.Get("/api/plan/history?weeks=0", w.Admin), 422)
	w.WantStatus(w.Get("/api/plan/history?weeks=53", w.Admin), 422)
}

func TestRecipeHistory(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-12", "dinner", fields{"recipe_id": r["id"]})
	skipped := planEntry(t, w, w.Admin, "2026-10-19", "dinner", fields{"recipe_id": r["id"]})
	w.Do("PATCH", entryPath(skipped), fields{"eaten": false}, w.Admin)
	planEntry(t, w, w.Admin, "2026-10-26", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-11-02", "dinner", fields{"recipe_id": r["id"]})
	var got []string
	w.Decode(w.Get(idPath(r, "/history"), w.Admin), &got)
	if !reflect.DeepEqual(got, []string{"2026-10-26", "2026-10-12"}) {
		t.Fatalf("history = %v", got)
	}
	w.WantError(w.Get("/api/recipes/9999/history", w.Admin), 404, "recipe_not_found")
}

func TestRecipePlannedAhead(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	other := createRecipe(t, w, w.Admin, "Anderes")
	planEntry(t, w, w.Admin, "2026-10-26", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-11-02", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-11-02", "breakfast", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-10-30", "lunch", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-11-03", "dinner", fields{"recipe_id": other["id"]})
	// From today on, in the order of the days and their meals
	got := w.List(w.Get(idPath(r, "/planned"), w.Admin))
	want := []map[string]any{
		{"date": "2026-10-30", "slot": "lunch"}, {"date": "2026-11-02", "slot": "breakfast"}, {"date": "2026-11-02", "slot": "dinner"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planned = %v", got)
	}
	w.WantStatus(w.Get("/api/recipes/9999/planned", w.Admin), 404)
}

func TestRecipePlannedOncePerPlaceForKidsAndDeleted(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planned := func(as *apitest.Person) []map[string]any { return w.List(w.Get(idPath(r, "/planned"), as)) }
	if got := planned(w.Admin); len(got) != 0 {
		t.Fatalf("planned = %v", got)
	}
	planEntry(t, w, w.Admin, "2026-11-02", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-11-02", "dinner", fields{"recipe_id": r["id"]})
	want := []map[string]any{{"date": "2026-11-02", "slot": "dinner"}}
	if got := planned(w.Child("Lena")); !reflect.DeepEqual(got, want) {
		t.Fatalf("planned = %v", got)
	}
	// A deleted recipe still shows where it's planned
	w.Do("DELETE", idPath(r, ""), nil, w.Admin)
	if got := planned(w.Admin); !reflect.DeepEqual(got, want) {
		t.Fatalf("planned = %v", got)
	}
}

// Closing marks all seven days; a week closed under another first day shows open (spec 2026-11-06).
func TestClosedWeekIsStoredAsPythonWritesIt(t *testing.T) {
	w := newWorld(t)
	setToday(w, "2026-11-02")
	w.WantStatus(w.Do("POST", "/api/plan/close", fields{"start": "2026-10-24"}, w.Admin), 200)
	var start, end, by string
	if err := w.DB.QueryRow(`SELECT CAST(start AS TEXT), CAST("end" AS TEXT), closed_by FROM week_closures`).Scan(&start, &end, &by); err != nil {
		t.Fatal(err)
	}
	if start != "2026-10-24" || end != "2026-10-30" || by != "1" {
		t.Fatalf("closure = %s %s %s", start, end, by)
	}
	if !strings.Contains(string(w.Body(w.Get("/api/plan?start=2026-10-24", w.Admin))), `"closed":true`) {
		t.Fatal("closed")
	}
}
