package api_test

// The week plan (tests/test_plan.py, test_close_history.py). Invented data; "today" is Friday 2026-10-30 unless a test
// moves it.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestDefaultWeekIsTheOneOfTomorrow(t *testing.T) {
	w := newWorld(t)
	got := week(w, w.Admin, "/api/plan")
	days := got["days"].([]any)
	if got["start"] != "2026-10-31" || len(days) != 7 || days[6] != "2026-11-06" {
		t.Fatalf("week = %v", got)
	}
	if got["total_slots"] != 14.0 || got["planned_slots"] != 0.0 || got["today"] != "2026-10-30" {
		t.Fatalf("week = %v", got)
	}
}

func TestAnyDateGivesItsWeek(t *testing.T) {
	w := newWorld(t)
	if got := week(w, w.Admin, "/api/plan?start=2026-11-03"); got["start"] != "2026-10-31" || got["end"] != "2026-11-06" {
		t.Fatalf("week = %v", got)
	}
}

// 23:30 UTC on Sunday 2026-12-20 is Monday the 21st at home (Zurich): "today" and the week of tomorrow follow it.
func TestWeekAroundMidnightInZurich(t *testing.T) {
	w := newWorld(t)
	at, err := parseUTC("2026-12-20 23:30")
	if err != nil {
		t.Fatal(err)
	}
	w.Clock.Set(at)
	w.WantStatus(w.Do("PATCH", "/api/settings", fields{"week_start": 0}, w.Admin), 200)
	got := week(w, w.Admin, "/api/plan")
	if got["today"] != "2026-12-21" || got["start"] != "2026-12-22" && got["start"] != "2026-12-21" {
		t.Fatalf("week = %v", got)
	}
	// Tomorrow is Tuesday the 22nd, in the week that began on Monday the 21st
	if got["start"] != "2026-12-21" || got["end"] != "2026-12-27" {
		t.Fatalf("week = %v", got)
	}
	// An entry of "today" (the 21st at home) is not eaten yet, one of the 20th is
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-12-20", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-12-21", "dinner", fields{"recipe_id": r["id"]})
	if got := w.JSON(w.Get(idPath(r, ""), w.Admin)); got["times_eaten"] != 1.0 || got["last_eaten"] != "2026-12-20" {
		t.Fatalf("recipe = %v", got)
	}
}

func TestPlanRecipeWithFamilySize(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"]})
	if entry["people"] != 4.0 || entry["recipe"].(map[string]any)["title"] != r["title"] || entry["note"] != nil {
		t.Fatalf("entry = %v", entry)
	}
	if entry["eaten"] != true || entry["recipe_deleted"] != false {
		t.Fatalf("entry = %v", entry)
	}
	w.Do("PATCH", "/api/settings", fields{"family_size": 5}, w.Admin)
	if got := planEntry(t, w, w.Admin, "2026-11-01", "dinner", fields{"recipe_id": r["id"]}); got["people"] != 5.0 {
		t.Fatalf("entry = %v", got)
	}
	var people []any
	for _, e := range week(w, w.Admin, "/api/plan?start=2026-10-31")["entries"].([]any) {
		people = append(people, e.(map[string]any)["people"])
	}
	if len(people) != 2 || people[0] != 4.0 || people[1] != 5.0 {
		t.Fatalf("people = %v", people)
	}
}

func TestPlanNote(t *testing.T) {
	w := newWorld(t)
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": " Pizza-Abend ", "people": 3})
	if entry["note"] != "Pizza-Abend" || entry["people"] != nil || entry["recipe"] != nil {
		t.Fatalf("entry = %v", entry)
	}
}

func TestRecipeOrNote(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	for _, more := range []fields{{}, {"recipe_id": r["id"], "note": "x"}, {"note": "   "}} {
		body := fields{"date": "2026-10-31", "slot": "dinner"}
		for k, v := range more {
			body[k] = v
		}
		response := w.Do("POST", "/api/plan/entries", body, w.Admin)
		if response.StatusCode != 422 || !strings.Contains(string(w.Body(response)), "recipe_or_note") {
			t.Errorf("%v: %d %s", more, response.StatusCode, w.Body(response))
		}
	}
}

func TestSlotOrderAndPositions(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Salat"})
	planEntry(t, w, w.Admin, "2026-10-31", "breakfast", fields{"note": "Zopf"})
	got := week(w, w.Admin, "/api/plan")
	var places []string
	for _, e := range got["entries"].([]any) {
		e := e.(map[string]any)
		places = append(places, e["slot"].(string)+itoa(int64(e["position"].(float64))))
	}
	if strings.Join(places, " ") != "breakfast0 dinner0 dinner1" {
		t.Fatalf("places = %v", places)
	}
	// breakfast is not counted without a history of it
	if got["planned_slots"] != 1.0 {
		t.Fatalf("planned_slots = %v", got["planned_slots"])
	}
}

func TestMoveEntry(t *testing.T) {
	w := newWorld(t)
	first := planEntry(t, w, w.Admin, "2026-11-01", "lunch", fields{"note": "Da"})
	moving := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Weg"})
	moved := w.JSON(w.Do("PATCH", entryPath(moving), fields{"date": "2026-11-01", "slot": "lunch"}, w.Admin))
	if moved["date"] != "2026-11-01" || moved["slot"] != "lunch" || moved["position"] != 1.0 {
		t.Fatalf("moved = %v", moved)
	}
	if first["position"] != 0.0 {
		t.Fatalf("first = %v", first)
	}
}

func TestPatchPeopleAndNote(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"]})
	if got := w.JSON(w.Do("PATCH", entryPath(entry), fields{"people": 2.5}, w.Admin)); got["people"] != 2.5 {
		t.Fatalf("got %v", got)
	}
	note := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Resten"})
	if got := w.JSON(w.Do("PATCH", entryPath(note), fields{"note": "Auswärts"}, w.Admin)); got["note"] != "Auswärts" {
		t.Fatalf("got %v", got)
	}
}

func TestChildPlansMovesDeletes(t *testing.T) {
	w := newWorld(t)
	kid := w.Child("Lena")
	entry := planEntry(t, w, kid, "2026-10-31", "dinner", fields{"note": "Pancakes"})
	w.WantStatus(w.Do("PATCH", entryPath(entry), fields{"slot": "breakfast"}, kid), 200)
	w.WantStatus(w.Do("DELETE", entryPath(entry), nil, kid), 204)
}

func TestDeletedRecipe(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"]})
	w.Do("DELETE", idPath(r, ""), nil, w.Admin)
	response := w.Do("POST", "/api/plan/entries", fields{"date": "2026-11-01", "slot": "dinner", "recipe_id": r["id"]}, w.Admin)
	w.WantError(response, 400, "recipe_deleted")
	listed := week(w, w.Admin, "/api/plan")["entries"].([]any)[0].(map[string]any)
	if listed["recipe_deleted"] != true || listed["recipe"].(map[string]any)["title"] != r["title"] {
		t.Fatalf("listed = %v", listed)
	}
	w.WantStatus(w.Do("DELETE", entryPath(entry), nil, w.Admin), 204)
}

func TestTwoDevicesAddToTheSameSlot(t *testing.T) {
	w := newWorld(t)
	kid := w.Child("Lena")
	planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Von Papa"})
	planEntry(t, w, kid, "2026-10-31", "dinner", fields{"note": "Von Lena"})
	var notes []string
	for _, e := range week(w, kid, "/api/plan")["entries"].([]any) {
		notes = append(notes, e.(map[string]any)["note"].(string))
	}
	if strings.Join(notes, "|") != "Von Papa|Von Lena" {
		t.Fatalf("notes = %v", notes)
	}
}

func TestErrors(t *testing.T) {
	w := newWorld(t)
	w.WantError(w.Do("PATCH", "/api/plan/entries/999", fields{"people": 2}, w.Admin), 404, "entry_not_found")
	w.WantError(w.Do("DELETE", "/api/plan/entries/999", nil, w.Admin), 404, "entry_not_found")
	r := createRecipe(t, w, w.Admin, defaultTitle)
	bad := func(more fields) *http.Response {
		body := fields{"date": "2026-10-31", "slot": "dinner", "recipe_id": r["id"]}
		for k, v := range more {
			body[k] = v
		}
		return w.Do("POST", "/api/plan/entries", body, w.Admin)
	}
	w.WantStatus(bad(fields{"people": 0}), 422)
	w.WantStatus(bad(fields{"slot": "brunch"}), 422)
	w.WantStatus(bad(fields{"date": "31.10.2026"}), 422)
	w.WantError(bad(fields{"recipe_id": 999}), 404, "recipe_not_found")
	// A blank note in a patch is no note
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Resten"})
	w.WantStatus(w.Do("PATCH", entryPath(entry), fields{"note": "  "}, w.Admin), 422)
	w.WantStatus(w.Do("PATCH", entryPath(entry), fields{"position": -1}, w.Admin), 422)
	w.WantStatus(w.Do("PATCH", entryPath(entry), fields{"slot": nil, "date": nil, "eaten": nil}, w.Admin), 200)
}

func TestPlanNeedsLogin(t *testing.T) {
	w := newWorld(t)
	for _, path := range []string{"/api/plan", "/api/plan/history", "/api/recipes/1/history", "/api/recipes/1/planned"} {
		w.WantStatus(w.Send("GET", path, nil), 401)
	}
}

// A counter without history counts Zmittag and Znacht: nobody fills every Zmorge and Znüni (UX review).
func TestCounterWithoutHistoryCountsLunchAndDinner(t *testing.T) {
	w := newWorld(t)
	planEntry(t, w, w.Admin, "2026-10-31", "breakfast", fields{"note": "Zopf"})
	planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Pizza"})
	got := week(w, w.Admin, "/api/plan?start=2026-10-31")
	if got["planned_slots"] != 1.0 || got["total_slots"] != 14.0 {
		t.Fatalf("week = %v", got)
	}
}

// A slot counts once it was planned on at least half the days of the four weeks before.
func TestCounterCountsTheSlotsTheFamilyPlans(t *testing.T) {
	w := newWorld(t)
	for n := 0; n < 14; n++ {
		day := "2026-10-" + twoDigits(3+n)
		planEntry(t, w, w.Admin, day, "breakfast", fields{"note": "Müesli"})
		planEntry(t, w, w.Admin, day, "dinner", fields{"note": "Znacht"})
	}
	planEntry(t, w, w.Admin, "2026-10-04", "snack", fields{"note": "Apfel"})               // once: not regular
	if got := week(w, w.Admin, "/api/plan?start=2026-10-31"); got["total_slots"] != 14.0 { // breakfast and dinner; lunch never planned
		t.Fatalf("week = %v", got)
	}
	planEntry(t, w, w.Admin, "2026-10-31", "breakfast", fields{"note": "Zopf"})
	planEntry(t, w, w.Admin, "2026-10-31", "snack", fields{"note": "Kuchen"})
	if got := week(w, w.Admin, "/api/plan?start=2026-10-31"); got["planned_slots"] != 1.0 {
		t.Fatalf("week = %v", got)
	}
}

// Weeks planned ahead count the same slots as next week: the four weeks before today, not before that week.
func TestCounterForAWeekFarAheadUsesTheHistoryUpToToday(t *testing.T) {
	w := newWorld(t)
	for n := 0; n < 14; n++ {
		planEntry(t, w, w.Admin, "2026-10-"+twoDigits(3+n), "breakfast", fields{"note": "Müesli"})
	}
	for _, start := range []string{"2026-10-31", "2026-11-21", "2026-12-26"} {
		if got := week(w, w.Admin, "/api/plan?start="+start); got["total_slots"] != 7.0 {
			t.Errorf("%s: week = %v", start, got)
		}
	}
}

func TestCounterThirteenDaysIsNotRegular(t *testing.T) {
	w := newWorld(t)
	for n := 0; n < 13; n++ {
		planEntry(t, w, w.Admin, "2026-10-"+twoDigits(3+n), "breakfast", fields{"note": "Müesli"})
	}
	if got := week(w, w.Admin, "/api/plan?start=2026-10-31"); got["total_slots"] != 14.0 {
		t.Fatalf("week = %v", got)
	}
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + itoa(int64(n))
	}
	return itoa(int64(n))
}

// What is stored is what Python writes: dates as text, the time with its fraction, booleans as 0 and 1.
func TestEntryIsStoredAsPythonWritesIt(t *testing.T) {
	w := newWorld(t)
	setToday(w, "2026-10-30")
	r := createRecipe(t, w, w.Admin, defaultTitle)
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"], "people": 2.5})
	w.Do("PATCH", entryPath(entry), fields{"eaten": false}, w.Admin)
	var day, slot, created, typeOfPeople string
	var people float64
	var eaten, by int
	err := w.DB.QueryRow(`SELECT CAST(date AS TEXT), slot, CAST(created_at AS TEXT), people, typeof(people), CAST(eaten AS INTEGER), created_by FROM plan_entries`).
		Scan(&day, &slot, &created, &people, &typeOfPeople, &eaten, &by)
	if err != nil {
		t.Fatal(err)
	}
	if day != "2026-10-31" || slot != "dinner" || created != "2026-10-30 12:00:00.000000" || people != 2.5 || typeOfPeople != "real" || eaten != 0 || by != 1 {
		t.Fatalf("stored %s %s %s %v %s %d %d", day, slot, created, people, typeOfPeople, eaten, by)
	}
}

// Moving an entry out of the open shopping list's week unticks it (spec 2026-11-06); deleting it takes its tick too.
func TestMovedEntryLeavesTheShoppingList(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	inside := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"]})
	other := planEntry(t, w, w.Admin, "2026-11-01", "dinner", fields{"recipe_id": r["id"]})
	w.Exec(`INSERT INTO shopping_lists (week_start, created_at, updated_at, singleton) VALUES ('2026-10-31', '2026-10-30 12:00:00.000000', '2026-10-30 12:00:00.000000', 1)`)
	w.Exec(`INSERT INTO shopping_meals (list_id, entry_id) VALUES (1, ?), (1, ?)`, int64(inside["id"].(float64)), int64(other["id"].(float64)))
	count := func() int {
		var n int
		if err := w.DB.QueryRow(`SELECT count(*) FROM shopping_meals`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Within the week: still ticked
	w.WantStatus(w.Do("PATCH", entryPath(inside), fields{"date": "2026-11-02"}, w.Admin), 200)
	if count() != 2 {
		t.Fatalf("ticks after a move inside the week: %d", count())
	}
	w.WantStatus(w.Do("PATCH", entryPath(inside), fields{"date": "2026-11-20"}, w.Admin), 200)
	if count() != 1 {
		t.Fatalf("ticks after a move out: %d", count())
	}
	w.WantStatus(w.Do("PATCH", entryPath(other), fields{"slot": "lunch"}, w.Admin), 200)
	if count() != 1 {
		t.Fatalf("ticks after a slot change: %d", count())
	}
	w.WantStatus(w.Do("DELETE", entryPath(other), nil, w.Admin), 204)
	if count() != 0 {
		t.Fatalf("ticks after a delete: %d", count())
	}
}

// Every date input is read as Python's date.fromisoformat does: YYYY-MM-DD, years 1 to 9999 (Go's parser takes year 0).
func TestDatesAreReadAsPythonReadsThem(t *testing.T) {
	w := newWorld(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	entry := planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"recipe_id": r["id"]})
	inputs := map[string]func(day string) *http.Response{
		"plan start": func(day string) *http.Response { return w.Get("/api/plan?start="+url.QueryEscape(day), w.Admin) },
		"history":    func(day string) *http.Response { return w.Get("/api/plan/history?before="+url.QueryEscape(day), w.Admin) },
		"add entry": func(day string) *http.Response {
			return w.Do("POST", "/api/plan/entries", fields{"date": day, "slot": "dinner", "recipe_id": r["id"]}, w.Admin)
		},
		"patch entry": func(day string) *http.Response { return w.Do("PATCH", entryPath(entry), fields{"date": day}, w.Admin) },
		"close week":  func(day string) *http.Response { return w.Do("POST", "/api/plan/close", fields{"start": day}, w.Admin) },
		"start shopping": func(day string) *http.Response {
			return w.Do("POST", "/api/shopping", fields{"week_start": day}, w.Admin)
		},
	}
	for name, send := range inputs {
		for _, day := range []string{"0000-01-01", "0000-12-31", "10000-01-01", "20261031", "2026-1-5", "2026-10-3", "2026-13-01", "2026-02-30", "+2026-10-31", "2026-10-31 ", "%202026-10-31", "2026/10/31", "２０２６-10-31"} {
			if got := send(day); got.StatusCode != 422 {
				t.Errorf("%s %q: %d %s", name, day, got.StatusCode, w.Body(got))
			}
		}
	}
	for name, send := range inputs {
		// A good date is no 422 (other rules may still refuse it: a week not over, not a week's start)
		if got := send("2026-11-03"); got.StatusCode == 422 {
			t.Errorf("%s: a good date: %d %s", name, got.StatusCode, w.Body(got))
		}
	}
}

// The check is in the schema, so a date input added without it is found here.
func TestEveryDateInputHasTheYearCheck(t *testing.T) {
	w := newWorld(t)
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name   string         `json:"name"`
				Schema map[string]any `json:"schema"`
			} `json:"parameters"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(w.Body(w.Get("/openapi.json", w.Admin))), &doc); err != nil {
		t.Fatal(err)
	}
	dates := 0
	check := func(where string, schema map[string]any) {
		if schema["format"] == "date" {
			dates++
			if schema["pattern"] == nil {
				t.Errorf("%s: a date without the year check", where)
			}
		}
	}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			for _, p := range op.Parameters {
				check(method+" "+path+" "+p.Name, p.Schema)
			}
		}
	}
	for name, schema := range doc.Components.Schemas {
		if !strings.HasSuffix(name, "In") && !strings.HasSuffix(name, "Patch") {
			continue
		}
		for prop, s := range schema.Properties {
			check(name+"."+prop, s)
		}
	}
	if dates < 6 {
		t.Fatalf("%d date inputs found", dates)
	}
}
