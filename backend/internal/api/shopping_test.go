package api_test

// The shared shopping list and sending it to Bring! (tests/test_shopping_api.py). Invented data; Bring! is the world's
// fake (apitest.World.Bring), no test reaches the real service.

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend/internal/api"
	"github.com/frankandreas/family-meal-planner/backend/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend/internal/bring"
	"github.com/frankandreas/family-meal-planner/backend/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend/internal/shopping"
)

// WEEK is a Saturday: the default first day of the week.
const week0 = "2026-10-31"

// plusDays is a day and some days: "2026-10-31" + 1 is "2026-11-01".
func plusDays(day string, n int) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		panic(err)
	}
	return t.AddDate(0, 0, n).Format("2006-01-02")
}

var hoernli = []any{
	fields{"amount": 200, "unit": "g", "name": "Hörnli"},
	fields{"amount": 1, "unit": "tsp", "name": "Salz"},
}

// shoppingList is _get: the open list, nil when there is none.
func shoppingList(t *testing.T, w *apitest.World, as *apitest.Person) map[string]any {
	t.Helper()
	r := w.Get("/api/shopping", as)
	w.WantStatus(r, http.StatusOK)
	list, _ := w.JSON(r)["list"].(map[string]any)
	return list
}

// startList is _start: the answer to starting a list for a week.
func startList(w *apitest.World, as *apitest.Person, start string, more ...fields) *http.Response {
	body := fields{"week_start": start}
	for _, m := range more {
		for k, v := range m {
			body[k] = v
		}
	}
	return w.Do("POST", "/api/shopping", body, as)
}

func shoppingLine(t *testing.T, list map[string]any, name string) map[string]any {
	t.Helper()
	for _, l := range list["lines"].([]any) {
		if l := l.(map[string]any); l["name"] == name {
			return l
		}
	}
	t.Fatalf("no line %q in %v", name, list["lines"])
	return nil
}

func hasLine(list map[string]any, name string) bool {
	for _, l := range list["lines"].([]any) {
		if l.(map[string]any)["name"] == name {
			return true
		}
	}
	return false
}

// amountsOf are a line's amounts as (amount, unit) pairs.
func amountsOf(line map[string]any) []any {
	out := []any{}
	for _, a := range line["amounts"].([]any) {
		a := a.(map[string]any)
		out = append(out, []any{a["amount"], a["unit"]})
	}
	return out
}

func wantAmounts(t *testing.T, line map[string]any, want ...any) {
	t.Helper()
	if got := amountsOf(line); !reflect.DeepEqual(got, append([]any{}, want...)) {
		t.Fatalf("amounts = %v, want %v", got, want)
	}
}

func amt(amount float64, unit any) []any { return []any{amount, unit} }

func setupBring(t *testing.T, w *apitest.World, as *apitest.Person) {
	t.Helper()
	w.WantStatus(w.Do("POST", "/api/bring/login", fields{"email": "a@b.ch", "password": "geheim"}, as), 200)
	w.WantStatus(w.Do("PUT", "/api/bring/list", fields{"uuid": "fake-home"}, as), 200)
}

func sendList(w *apitest.World, as *apitest.Person, list map[string]any, specs ...map[string]string) *http.Response {
	s := map[string]string{}
	for _, m := range specs {
		for k, v := range m {
			s[k] = v
		}
	}
	return w.Do("POST", "/api/shopping/send", fields{"version": list["version"], "specs": s}, as)
}

type weekPlan struct {
	recipe, entry, note map[string]any
}

// plannedWeek is the `week` fixture: Älplermagronen for 6 on Saturday (recipe for 4), a note on Sunday.
func plannedWeek(t *testing.T, w *apitest.World) weekPlan {
	t.Helper()
	recipe := createRecipe(t, w, w.Admin, defaultTitle, fields{"ingredients": hoernli})
	return weekPlan{
		recipe: recipe,
		entry:  planEntry(t, w, w.Admin, week0, "dinner", fields{"recipe_id": recipe["id"], "people": 6}),
		note:   planEntry(t, w, w.Admin, plusDays(week0, 1), "dinner", fields{"note": "Resten"}),
	}
}

func entryURL(prefix string, entry map[string]any) string {
	return prefix + itoa(int64(entry["id"].(float64)))
}

func dropLine(w *apitest.World, as *apitest.Person, t *testing.T, name string) {
	key := shoppingLine(t, shoppingList(t, w, as), name)["key"]
	w.Do("PUT", "/api/shopping/lines", fields{"key": key, "buy": false}, as)
}

func TestNothingOpen(t *testing.T) {
	w := newWorld(t)
	if shoppingList(t, w, w.Admin) != nil {
		t.Fatal("a list is open")
	}
}

func TestStartTicksRecipeEntriesOnly(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	r := startList(w, w.Admin, week0)
	w.WantStatus(r, 200)
	list := w.JSON(r)
	meals := list["meals"].([]any)
	if len(meals) != 1 {
		t.Fatalf("meals = %v", meals)
	}
	if m := meals[0].(map[string]any); m["entry_id"] != p.entry["id"] || m["title"] != "Älplermagronen" || m["ticked"] != true {
		t.Fatalf("meal = %v", m)
	}
	notes := list["notes"].([]any)
	if len(notes) != 1 || notes[0].(map[string]any)["note"] != "Resten" {
		t.Fatalf("notes = %v", notes)
	}
	if list["week_start"] != week0 || list["week_end"] != plusDays(week0, 6) {
		t.Fatalf("list = %v", list)
	}
}

func TestLinesScaledPerEntry(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	list := w.JSON(startList(w, w.Admin, week0))
	line := shoppingLine(t, list, "Hörnli")
	wantAmounts(t, line, amt(300, "g"))
	if !reflect.DeepEqual(line["meals"], []any{"Älplermagronen"}) || line["buy"] != true {
		t.Fatalf("line = %v", line)
	}
}

func TestEntryWithoutPeopleUsesFamilySize(t *testing.T) {
	w := newWorld(t)
	w.Do("PATCH", "/api/settings", fields{"family_size": 2}, w.Admin)
	r := createRecipe(t, w, w.Admin, "A", fields{"ingredients": hoernli})
	planEntry(t, w, w.Admin, week0, "dinner", fields{"recipe_id": r["id"]})
	people := w.JSON(startList(w, w.Admin, week0))["meals"].([]any)[0].(map[string]any)["people"]
	wantAmounts(t, shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli"), amt(100, "g"))
	if people != nil && people != 2.0 {
		t.Fatalf("people = %v", people)
	}
}

func TestSameRecipeTwiceCountsTwice(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	planEntry(t, w, w.Admin, plusDays(week0, 2), "dinner", fields{"recipe_id": p.recipe["id"], "people": 4})
	startList(w, w.Admin, week0)
	wantAmounts(t, shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli"), amt(500, "g"))
}

func TestLaterEntryUnticked(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	later := planEntry(t, w, w.Admin, plusDays(week0, 3), "dinner", fields{"recipe_id": p.recipe["id"]})
	meals := shoppingList(t, w, w.Admin)["meals"].([]any)
	var got [][2]any
	for _, m := range meals {
		m := m.(map[string]any)
		got = append(got, [2]any{m["entry_id"], m["ticked"]})
	}
	if !reflect.DeepEqual(got, [][2]any{{p.entry["id"], true}, {later["id"], false}}) {
		t.Fatalf("meals = %v", got)
	}
}

func TestTickAndUntick(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	url := entryURL("/api/shopping/meals/", p.entry)
	list := w.JSON(w.Do("PUT", url, fields{"ticked": false}, w.Admin))
	if list["meals"].([]any)[0].(map[string]any)["ticked"] != false || len(list["lines"].([]any)) != 0 {
		t.Fatalf("list = %v", list)
	}
	list = w.JSON(w.Do("PUT", url, fields{"ticked": true}, w.Admin))
	wantAmounts(t, shoppingLine(t, list, "Hörnli"), amt(300, "g"))
}

func TestTickOutsideWeekOrNoteRefused(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	other := planEntry(t, w, w.Admin, plusDays(week0, 7), "dinner", fields{"recipe_id": p.recipe["id"]})
	for _, id := range []any{other["id"], p.note["id"], 999999.0} {
		r := w.Do("PUT", "/api/shopping/meals/"+itoa(int64(id.(float64))), fields{"ticked": true}, w.Admin)
		w.WantError(r, 400, "shopping_not_in_week")
	}
}

func TestDeletedEntryDropsOut(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	w.Do("DELETE", entryURL("/api/plan/entries/", p.entry), nil, w.Admin)
	list := shoppingList(t, w, w.Admin)
	if len(list["meals"].([]any)) != 0 || len(list["lines"].([]any)) != 0 {
		t.Fatalf("list = %v", list)
	}
}

func tickedOf(list map[string]any) []any {
	out := []any{}
	for _, m := range list["meals"].([]any) {
		out = append(out, m.(map[string]any)["ticked"])
	}
	return out
}

func TestEntryMovedOutAndBackIsUnticked(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	url := entryURL("/api/plan/entries/", p.entry)
	w.Do("PATCH", url, fields{"date": plusDays(week0, 7)}, w.Admin)
	if meals := shoppingList(t, w, w.Admin)["meals"].([]any); len(meals) != 0 {
		t.Fatalf("meals = %v", meals)
	}
	w.Do("PATCH", url, fields{"date": week0}, w.Admin)
	if got := tickedOf(shoppingList(t, w, w.Admin)); !reflect.DeepEqual(got, []any{false}) {
		t.Fatalf("ticked = %v", got)
	}
}

func TestEntryMovedWithinWeekStaysTicked(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	w.Do("PATCH", entryURL("/api/plan/entries/", p.entry), fields{"date": plusDays(week0, 4), "slot": "lunch"}, w.Admin)
	if got := tickedOf(shoppingList(t, w, w.Admin)); !reflect.DeepEqual(got, []any{true}) {
		t.Fatalf("ticked = %v", got)
	}
}

func TestRecipeDeletedAfterPlanningStillCounts(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	w.Do("DELETE", idPath(p.recipe, ""), nil, w.Admin)
	wantAmounts(t, shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli"), amt(300, "g"))
}

func TestStapleStartsDropped(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	salz := shoppingLine(t, w.JSON(startList(w, w.Admin, week0)), "Salz")
	if salz["staple"] != true || salz["buy"] != false {
		t.Fatalf("salz = %v", salz)
	}
}

func TestKeptStapleStaysKept(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	key := shoppingLine(t, shoppingList(t, w, w.Admin), "Salz")["key"]
	list := w.JSON(w.Do("PUT", "/api/shopping/lines", fields{"key": key, "buy": true}, w.Admin))
	if shoppingLine(t, list, "Salz")["buy"] != true {
		t.Fatalf("list = %v", list)
	}
	w.Do("PATCH", "/api/settings", fields{"staples": []string{"Pfeffer"}}, w.Admin)
	if shoppingLine(t, shoppingList(t, w, w.Admin), "Salz")["buy"] != true {
		t.Fatal("not kept")
	}
	w.Do("PATCH", "/api/settings", fields{"staples": []string{"Salz", "Pfeffer"}}, w.Admin)
	if shoppingLine(t, shoppingList(t, w, w.Admin), "Salz")["buy"] != true {
		t.Fatal("not kept")
	}
}

func TestChoiceRemovedGoesBackToDefault(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	key := shoppingLine(t, shoppingList(t, w, w.Admin), "Salz")["key"]
	w.Do("PUT", "/api/shopping/lines", fields{"key": key, "buy": true}, w.Admin)
	list := w.JSON(w.Do("PUT", "/api/shopping/lines", fields{"key": key, "buy": nil}, w.Admin))
	if shoppingLine(t, list, "Salz")["buy"] != false {
		t.Fatalf("list = %v", list)
	}
}

func TestDropSurvivesAmountChange(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	startList(w, w.Admin, week0)
	dropLine(w, w.Admin, t, "Hörnli")
	w.Do("PATCH", entryURL("/api/plan/entries/", p.entry), fields{"people": 8}, w.Admin)
	line := shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli")
	if line["buy"] != false {
		t.Fatalf("line = %v", line)
	}
	wantAmounts(t, line, amt(400, "g"))
}

func TestExtraAddedAndRemoved(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	list := w.JSON(w.Do("POST", "/api/shopping/extras", fields{"name": " WC-Papier ", "amount": "2 Pack"}, w.Admin))
	extras := list["extras"].([]any)
	if len(extras) != 1 || extras[0].(map[string]any)["name"] != "WC-Papier" || extras[0].(map[string]any)["amount"] != "2 Pack" {
		t.Fatalf("extras = %v", extras)
	}
	line := shoppingLine(t, list, "WC-Papier")
	if len(line["amounts"].([]any)) != 0 || !reflect.DeepEqual(line["extras"], []any{"2 Pack"}) || line["buy"] != true {
		t.Fatalf("line = %v", line)
	}
	id := extras[0].(map[string]any)["id"]
	list = w.JSON(w.Do("DELETE", "/api/shopping/extras/"+itoa(int64(id.(float64))), nil, w.Admin))
	if len(list["extras"].([]any)) != 0 || hasLine(list, "WC-Papier") {
		t.Fatalf("list = %v", list)
	}
}

func TestExtraValidated(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	for _, body := range []fields{
		{"name": "", "amount": ""}, {"name": strings.Repeat("x", 101), "amount": ""}, {"name": "A", "amount": strings.Repeat("x", 51)},
	} {
		w.WantStatus(w.Do("POST", "/api/shopping/extras", body, w.Admin), 422)
	}
}

func TestExtraMergesWithLine(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	list := w.JSON(w.Do("POST", "/api/shopping/extras", fields{"name": "hörnli", "amount": "1 Pack"}, w.Admin))
	line := shoppingLine(t, list, "Hörnli")
	wantAmounts(t, line, amt(300, "g"))
	if !reflect.DeepEqual(line["extras"], []any{"1 Pack"}) {
		t.Fatalf("line = %v", line)
	}
	same := 0
	for _, l := range list["lines"].([]any) {
		if l.(map[string]any)["key"] == line["key"] {
			same++
		}
	}
	if same != 1 {
		t.Fatalf("%d lines with the key", same)
	}
}

func TestOtherWeekConflictAndReplace(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	again := startList(w, w.Admin, week0)
	if again.StatusCode != 200 || w.JSON(again)["week_start"] != week0 {
		t.Fatalf("again = %d %s", again.StatusCode, w.Body(again))
	}
	next := plusDays(week0, 7)
	w.WantError(startList(w, w.Admin, next), 409, "shopping_other_week")
	if shoppingList(t, w, w.Admin)["week_start"] != week0 {
		t.Fatal("the list moved")
	}
	replaced := startList(w, w.Admin, next, fields{"replace": true})
	if replaced.StatusCode != 200 || w.JSON(replaced)["week_start"] != next {
		t.Fatalf("replaced = %d %s", replaced.StatusCode, w.Body(replaced))
	}
}

func TestBadWeekStart(t *testing.T) {
	w := newWorld(t)
	w.WantError(startList(w, w.Admin, plusDays(week0, 1)), 400, "shopping_bad_week")
}

func TestDiscard(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	w.WantStatus(w.Do("DELETE", "/api/shopping", nil, w.Admin), 204)
	if shoppingList(t, w, w.Admin) != nil {
		t.Fatal("still open")
	}
}

func TestChangesWithoutList(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	for _, r := range []*http.Response{
		w.Do("PUT", entryURL("/api/shopping/meals/", p.entry), fields{"ticked": true}, w.Admin),
		w.Do("PUT", "/api/shopping/lines", fields{"key": "x", "buy": false}, w.Admin),
		w.Do("POST", "/api/shopping/extras", fields{"name": "A", "amount": ""}, w.Admin),
		w.Do("DELETE", "/api/shopping/extras/1", nil, w.Admin),
		w.Do("POST", "/api/shopping/send", fields{"version": "x", "specs": fields{}}, w.Admin),
	} {
		w.WantError(r, 404, "shopping_none")
	}
}

func TestShowsWhoStartedAndChanged(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	mama := w.Parent("Mama")
	list := w.JSON(startList(w, w.Admin, week0))
	if list["started_by"] != "Admin" || list["changed_by"] != "Admin" {
		t.Fatalf("list = %v", list)
	}
	key := shoppingLine(t, list, "Hörnli")["key"]
	list = w.JSON(w.Do("PUT", "/api/shopping/lines", fields{"key": key, "buy": false}, mama))
	if list["started_by"] != "Admin" || list["changed_by"] != "Mama" || list["changed_at"] == "" || list["changed_at"] == nil {
		t.Fatalf("list = %v", list)
	}
	if shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli")["buy"] != false {
		t.Fatal("not dropped")
	}
}

func TestShoppingChildrenRefused(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	kid := w.Child("Lena")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/shopping", nil}, {"POST", "/api/shopping", fields{"week_start": week0}}, {"DELETE", "/api/shopping", nil},
		{"PUT", "/api/shopping/meals/1", fields{"ticked": true}}, {"PUT", "/api/shopping/lines", fields{"key": "x", "buy": false}},
		{"PUT", "/api/shopping/names", fields{"key": "x", "name": "y"}}, {"GET", "/api/shopping/articles", nil},
		{"POST", "/api/shopping/extras", fields{"name": "A", "amount": ""}}, {"DELETE", "/api/shopping/extras/1", nil},
		{"POST", "/api/shopping/send", fields{"version": "x", "specs": fields{}}}, {"GET", "/api/bring", nil},
		{"POST", "/api/bring/login", fields{"email": "a@b.ch", "password": "p"}}, {"GET", "/api/bring/lists", nil},
		{"PUT", "/api/bring/list", fields{"uuid": "fake-home"}}, {"DELETE", "/api/bring", nil},
	} {
		if r := w.Do(c.method, c.path, c.body, kid); r.StatusCode != 403 {
			t.Errorf("%s %s: %d %s", c.method, c.path, r.StatusCode, w.Body(r))
		}
	}
}

func TestBringLoginListsAndChoice(t *testing.T) {
	w := newWorld(t)
	none := fields{"email": nil, "list_uuid": nil, "list_name": nil}
	if got := w.JSON(w.Get("/api/bring", w.Admin)); !reflect.DeepEqual(map[string]any(got), map[string]any(none)) {
		t.Fatalf("bring = %v", got)
	}
	if got := w.Detail(w.Get("/api/bring/lists", w.Admin)); got != "bring_not_set_up" {
		t.Fatalf("detail = %v", got)
	}
	w.WantError(w.Do("POST", "/api/bring/login", fields{"email": "a@b.ch", "password": "wrong"}, w.Admin), 400, "bring_login_failed")
	if w.JSON(w.Get("/api/bring", w.Admin))["email"] != nil {
		t.Fatal("a failed login was stored")
	}
	ok := w.JSON(w.Do("POST", "/api/bring/login", fields{"email": "a@b.ch", "password": "geheim"}, w.Admin))
	wantLists := map[string]any{"lists": []any{
		map[string]any{"uuid": "fake-home", "name": "Zuhause"}, map[string]any{"uuid": "fake-office", "name": "Büro"},
	}}
	if !reflect.DeepEqual(map[string]any(ok), wantLists) {
		t.Fatalf("lists = %v", ok)
	}
	w.WantError(w.Do("PUT", "/api/bring/list", fields{"uuid": "nope"}, w.Admin), 400, "bring_unknown_list")
	chosen := w.JSON(w.Do("PUT", "/api/bring/list", fields{"uuid": "fake-home"}, w.Admin))
	if !reflect.DeepEqual(map[string]any(chosen), map[string]any{"email": "a@b.ch", "list_uuid": "fake-home", "list_name": "Zuhause"}) {
		t.Fatalf("chosen = %v", chosen)
	}
	shown := w.Get("/api/bring", w.Admin)
	if !reflect.DeepEqual(map[string]any(w.JSON(shown)), map[string]any(chosen)) || strings.Contains(string(w.Body(shown)), "geheim") {
		t.Fatalf("shown = %s", w.Body(shown))
	}
	if name := w.JSON(w.Get("/api/bring/lists", w.Admin))["lists"].([]any)[1].(map[string]any)["name"]; name != "Büro" {
		t.Fatalf("name = %v", name)
	}
	// A new login clears the chosen list
	w.Do("POST", "/api/bring/login", fields{"email": "c@d.ch", "password": "geheim"}, w.Admin)
	if got := w.JSON(w.Get("/api/bring", w.Admin)); !reflect.DeepEqual(map[string]any(got), map[string]any{"email": "c@d.ch", "list_uuid": nil, "list_name": nil}) {
		t.Fatalf("bring = %v", got)
	}
	w.WantStatus(w.Do("DELETE", "/api/bring", nil, w.Admin), 204)
	if w.JSON(w.Get("/api/bring", w.Admin))["email"] != nil {
		t.Fatal("still logged in")
	}
}

func TestSendNeedsBring(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	list := w.JSON(startList(w, w.Admin, week0))
	w.WantError(sendList(w, w.Admin, list), 400, "bring_not_set_up")
	w.Do("POST", "/api/bring/login", fields{"email": "a@b.ch", "password": "geheim"}, w.Admin)
	w.WantError(sendList(w, w.Admin, list), 400, "bring_not_set_up")
}

func sent(w *apitest.World) []bring.Sent { return w.Bring.Sent() }

func TestSendSendsTickedLinesWithSpecsAndDeletes(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	startList(w, w.Admin, week0)
	list := w.JSON(w.Do("POST", "/api/shopping/extras", fields{"name": "WC-Papier", "amount": ""}, w.Admin))
	hoernliKey := shoppingLine(t, list, "Hörnli")["key"].(string)
	salzKey := shoppingLine(t, list, "Salz")["key"].(string)
	r := sendList(w, w.Admin, list, map[string]string{hoernliKey: "300 g", salzKey: "1 TL"})
	w.WantStatus(r, 200)
	if got := w.JSON(r); got["sent"] != 2.0 || got["kept"] != false {
		t.Fatalf("answer = %v", got)
	}
	want := []bring.Sent{{List: "fake-home", Items: []bring.Item{{Name: "Hörnli", Spec: "300 g"}, {Name: "WC-Papier"}}}}
	if got := sent(w); !reflect.DeepEqual(got, want) {
		t.Fatalf("sent = %v, want %v", got, want)
	}
	if shoppingList(t, w, w.Admin) != nil {
		t.Fatal("the list stays")
	}
}

func TestSendRefusedWhenChanged(t *testing.T) {
	changes := map[string]func(*testing.T, *apitest.World, weekPlan){
		"drop line": func(t *testing.T, w *apitest.World, _ weekPlan) { dropLine(w, w.Admin, t, "Hörnli") },
		"more people": func(_ *testing.T, w *apitest.World, p weekPlan) {
			w.Do("PATCH", entryURL("/api/plan/entries/", p.entry), fields{"people": 8}, w.Admin)
		},
		"other parent unticks": func(_ *testing.T, w *apitest.World, p weekPlan) {
			w.Do("PUT", entryURL("/api/shopping/meals/", p.entry), fields{"ticked": false}, w.Admin)
		},
		"extra added": func(_ *testing.T, w *apitest.World, _ weekPlan) {
			w.Do("POST", "/api/shopping/extras", fields{"name": "Milch", "amount": ""}, w.Admin)
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			p := plannedWeek(t, w)
			setupBring(t, w, w.Admin)
			seen := w.JSON(startList(w, w.Admin, week0))
			change(t, w, p)
			w.WantError(sendList(w, w.Admin, seen), 409, "shopping_changed")
			if len(sent(w)) != 0 || shoppingList(t, w, w.Admin) == nil {
				t.Fatalf("sent %v", sent(w))
			}
		})
	}
}

func TestSendFailureKeepsList(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	startList(w, w.Admin, week0)
	list := w.JSON(w.Do("POST", "/api/shopping/extras", fields{"name": "FAIL", "amount": ""}, w.Admin))
	w.WantError(sendList(w, w.Admin, list), 502, "bring_failed")
	if !reflect.DeepEqual(map[string]any(shoppingList(t, w, w.Admin)), map[string]any(list)) {
		t.Fatalf("the list changed: %v", shoppingList(t, w, w.Admin))
	}
	extraID := list["extras"].([]any)[0].(map[string]any)["id"]
	list = w.JSON(w.Do("DELETE", "/api/shopping/extras/"+itoa(int64(extraID.(float64))), nil, w.Admin))
	w.WantStatus(sendList(w, w.Admin, list), 200)
	all := sent(w)
	if names := all[len(all)-1].Items; len(names) != 1 || names[0].Name != "Hörnli" {
		t.Fatalf("sent = %v", all)
	}
}

func storedLogin(t *testing.T, w *apitest.World) q.BringLogin {
	t.Helper()
	login, err := q.New(w.DB).BringLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return login
}

// Only Bring!'s session (its tokens) is kept: a copy of the database or a backup gives away no password.
func TestThePasswordIsNeverStored(t *testing.T) {
	w := newWorld(t)
	setupBring(t, w, w.Admin)
	login := storedLogin(t, w)
	if login.Password.Valid || login.AccessToken.String == "" || login.RefreshToken.String == "" || login.Uuid.String != "fake-user" {
		t.Fatalf("login = %+v", login)
	}
	var rows int
	if err := w.DB.QueryRow(`SELECT count(*) FROM bring_login WHERE password IS NOT NULL OR instr(access_token || refresh_token, 'geheim') > 0`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows = %d, %v", rows, err)
	}
}

// A login from before: its password logs in once, then only the session is kept.
func TestAStoredPasswordBecomesASessionOnFirstUse(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	w.Exec(`UPDATE bring_login SET password = 'geheim', access_token = NULL, refresh_token = NULL, expires_at = NULL`)
	w.WantStatus(sendList(w, w.Admin, w.JSON(startList(w, w.Admin, week0))), 200)
	login := storedLogin(t, w)
	if login.Password.Valid || login.AccessToken.String == "" || len(sent(w)) == 0 {
		t.Fatalf("login = %+v", login)
	}
}

func TestAnExpiredSessionIsRenewed(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	w.Exec(`UPDATE bring_login SET expires_at = 0`)
	w.WantStatus(sendList(w, w.Admin, w.JSON(startList(w, w.Admin, week0))), 200)
	if storedLogin(t, w).AccessToken.String != "Bearer fake-renewed" || len(sent(w)) == 0 {
		t.Fatalf("login = %+v", storedLogin(t, w))
	}
}

func TestASessionBringEndedEarlyIsRenewedAndTriedAgain(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	w.Exec(`UPDATE bring_login SET access_token = 'Bearer stale'`)
	w.WantStatus(sendList(w, w.Admin, w.JSON(startList(w, w.Admin, week0))), 200)
	if storedLogin(t, w).AccessToken.String != "Bearer fake-renewed" || len(sent(w)) == 0 {
		t.Fatalf("login = %+v", storedLogin(t, w))
	}
}

// Bring! refuses the token (401) because another request renewed the session meanwhile: the renewed one is used, without
// renewing it a second time (with a rotating refresh token that second renewal would fail).
func TestASessionRenewedMeanwhileIsNotRenewedAgain(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	w.Bring.BeforeAdd = func(session bring.Session, _ string, _ []bring.Item) error {
		if session.Token == "Bearer fake" {
			// Another request renews the session while this one is under way
			w.Exec(`UPDATE bring_login SET access_token = 'Bearer other'`)
			return &bring.Failed{Code: "bring_failed", Reason: "HTTP 401", Status: 401}
		}
		return nil
	}
	w.WantStatus(sendList(w, w.Admin, w.JSON(startList(w, w.Admin, week0))), 200)
	if len(w.Bring.Refreshed()) != 0 || len(sent(w)) == 0 {
		t.Fatalf("refreshed %v, sent %v", w.Bring.Refreshed(), sent(w))
	}
}

// Bring! refuses to renew the session (password changed there): log in again in the settings.
func TestSendAfterBringEndedTheLoginKeepsList(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	w.Exec(`UPDATE bring_login SET refresh_token = 'revoked', expires_at = 0`)
	list := w.JSON(startList(w, w.Admin, week0))
	w.WantError(sendList(w, w.Admin, list), 400, "bring_login_expired")
	if shoppingList(t, w, w.Admin) == nil {
		t.Fatal("the list is gone")
	}
}

// Out of salt: adding "Salz" buys it, although Salz is usually at home (dropped by default).
func TestExtraWithNameOfDroppedLineIsBought(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	startList(w, w.Admin, week0)
	list := w.JSON(w.Do("POST", "/api/shopping/extras", fields{"name": "Salz", "amount": "1 Pack"}, w.Admin))
	if shoppingLine(t, list, "Salz")["buy"] != true {
		t.Fatalf("list = %v", list)
	}
	w.WantStatus(sendList(w, w.Admin, list), 200)
	var names []string
	for _, item := range sent(w)[0].Items {
		names = append(names, item.Name)
	}
	if !reflect.DeepEqual(names, []string{"Hörnli", "Salz"}) {
		t.Fatalf("names = %v", names)
	}
}

// The other parent adds something while Bring! is being called: the list stays, so it isn't lost. (The extra is written
// while Bring! is asked: no transaction is open then, or this would wait for ever.)
func TestChangeDuringSendKeepsList(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	list := w.JSON(startList(w, w.Admin, week0))
	w.Bring.AfterAdd = func(bring.Session, string, []bring.Item) {
		w.Exec(`INSERT INTO shopping_extras (list_id, name, amount, position) SELECT id, 'WC-Papier', '', 0 FROM shopping_lists`)
	}
	r := sendList(w, w.Admin, list)
	w.WantStatus(r, 200)
	if got := w.JSON(r); got["sent"] != 1.0 || got["kept"] != true {
		t.Fatalf("answer = %v", got)
	}
	kept := shoppingList(t, w, w.Admin)
	if kept == nil || shoppingLine(t, kept, "WC-Papier")["buy"] != true {
		t.Fatalf("kept = %v", kept)
	}
}

func TestSendWithoutChangeDeletes(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	list := w.JSON(startList(w, w.Admin, week0))
	if got := w.JSON(sendList(w, w.Admin, list)); got["sent"] != 1.0 || got["kept"] != false {
		t.Fatalf("answer = %v", got)
	}
}

// A meal planned meanwhile arrives unticked: it changes nothing that is sent, so the send goes through.
func TestNewUntickedMealDoesNotBlockSend(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	seen := w.JSON(startList(w, w.Admin, week0))
	lena := w.Child("Lena")
	planEntry(t, w, lena, plusDays(week0, 2), "dinner", fields{"recipe_id": p.recipe["id"]})
	r := sendList(w, w.Admin, seen)
	w.WantStatus(r, 200)
	if items := sent(w)[0].Items; len(items) != 1 || items[0].Name != "Hörnli" {
		t.Fatalf("sent = %v", sent(w))
	}
}

func TestEmptySendRefused(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	startList(w, w.Admin, week0)
	list := w.JSON(w.Do("PUT", entryURL("/api/shopping/meals/", p.entry), fields{"ticked": false}, w.Admin))
	w.WantError(sendList(w, w.Admin, list), 400, "shopping_empty")
	if len(sent(w)) != 0 || shoppingList(t, w, w.Admin) == nil {
		t.Fatal("something was sent or the list is gone")
	}
}

func listAndEntry(t *testing.T, w *apitest.World, p weekPlan) (listID, entryID int64) {
	t.Helper()
	startList(w, w.Admin, week0)
	list, err := q.New(w.DB).OpenShoppingList(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return list.ID, int64(p.entry["id"].(float64))
}

// The other parent's identical tick lands first: writing it again is no conflict.
func TestSameTickTwiceBeforeCommit(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	listID, entryID := listAndEntry(t, w, p)
	ctx := context.Background()
	for range 2 {
		if err := shopping.Tick(ctx, q.New(w.DB), listID, entryID, true); err != nil {
			t.Fatal(err)
		}
	}
	meals, err := q.New(w.DB).ShoppingMealsOf(ctx, listID)
	if err != nil || len(meals) != 1 {
		t.Fatalf("meals = %v, %v", meals, err)
	}
}

func TestSameChoiceTwiceBeforeCommit(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	listID, _ := listAndEntry(t, w, p)
	ctx := context.Background()
	for _, buy := range []bool{false, true} {
		if err := shopping.Choose(ctx, q.New(w.DB), listID, "hornli", buy); err != nil {
			t.Fatal(err)
		}
	}
	choices, err := q.New(w.DB).ShoppingChoicesOf(ctx, listID)
	if err != nil || len(choices) != 1 || choices[0].Key != "hornli" || !choices[0].Buy {
		t.Fatalf("choices = %v, %v", choices, err)
	}
}

// Both see no list and both start one: there is still only one.
func TestTwoParentsStartAtOnce(t *testing.T) {
	var hide atomic.Bool
	w := newWorld(t, apitest.WithOpenListHook(func(list q.ShoppingList, found bool) (q.ShoppingList, bool) {
		if hide.Load() {
			return q.ShoppingList{}, false
		}
		return list, found
	}))
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	hide.Store(true)
	same := startList(w, w.Admin, week0)
	w.WantStatus(same, 200)
	w.WantError(startList(w, w.Admin, plusDays(week0, 7)), 409, "shopping_other_week")
	var lists int
	if err := w.DB.QueryRow(`SELECT count(*) FROM shopping_lists`).Scan(&lists); err != nil || lists != 1 {
		t.Fatalf("lists = %d, %v", lists, err)
	}
}

func TestExtrasInTheOrderAdded(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	startList(w, w.Admin, week0)
	var listID int64
	if err := w.DB.QueryRow(`SELECT id FROM shopping_lists`).Scan(&listID); err != nil {
		t.Fatal(err)
	}
	// Inserted in reverse id order, so the rows' own order can't pass for "by id"
	for _, e := range []struct {
		id   int
		name string
	}{{20, "B"}, {10, "A"}} {
		w.Exec(`INSERT INTO shopping_extras (id, list_id, name, amount, position) VALUES (?, ?, ?, '', 0)`, e.id, listID, e.name)
	}
	first := shoppingList(t, w, w.Admin)
	var names []any
	for _, e := range first["extras"].([]any) {
		names = append(names, e.(map[string]any)["name"])
	}
	if !reflect.DeepEqual(names, []any{"A", "B"}) || shoppingList(t, w, w.Admin)["version"] != first["version"] {
		t.Fatalf("extras = %v", first["extras"])
	}
}

func TestBringLogin422DoesNotEchoPassword(t *testing.T) {
	w := newWorld(t)
	r := w.Do("POST", "/api/bring/login", fields{"email": "a@b.ch", "password": "geheim-" + strings.Repeat("x", 200)}, w.Admin)
	w.WantStatus(r, 422)
	if strings.Contains(string(w.Body(r)), "geheim") {
		t.Fatalf("answer = %s", w.Body(r))
	}
}

func TestSendToAListThatIsGone(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	setupBring(t, w, w.Admin)
	list := w.JSON(startList(w, w.Admin, week0))
	w.Bring.BeforeAdd = func(bring.Session, string, []bring.Item) error { return &bring.Failed{Code: bring.ListGone} }
	w.WantError(sendList(w, w.Admin, list), 502, "bring_list_gone")
}

// Only the unique index on shopping_lists.singleton means "a list exists": a foreign key failure and another unique
// failure are real errors.
func TestOnlyTheSingletonIndexIsTakenForAListThatExists(t *testing.T) {
	w := newWorld(t)
	p := plannedWeek(t, w)
	listID, entryID := listAndEntry(t, w, p)
	cases := map[string]struct {
		query string
		args  []any
		want  bool
	}{
		"second list":        {`INSERT INTO shopping_lists (week_start, singleton, created_at, updated_at) VALUES ('2026-11-07', 1, '2026-10-30 12:00:00.000000', '2026-10-30 12:00:00.000000')`, nil, true},
		"foreign key":        {`INSERT INTO shopping_meals (list_id, entry_id) VALUES (?, 999999)`, []any{listID}, false},
		"other unique, meal": {`INSERT INTO shopping_meals (list_id, entry_id) VALUES (?, ?)`, []any{listID, entryID}, false},
		"other unique, id":   {`INSERT INTO shopping_extras (id, list_id, name, amount, position) VALUES (1, ?, 'A', '', 0), (1, ?, 'B', '', 0)`, []any{listID, listID}, false},
	}
	for name, c := range cases {
		_, err := w.DB.Exec(c.query, c.args...)
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		if got := api.IsSingletonConflict(err); got != c.want {
			t.Errorf("%s: %v counted as %v", name, err, got)
		}
	}
}

// Another failure while starting (here: the list insert itself) is not taken for "a list exists": it is an
// error, and nothing is left of the half-started list.
func TestStartOnlyTakesTheOneListConflict(t *testing.T) {
	w := newWorld(t)
	plannedWeek(t, w)
	// The list insert itself fails, with a constraint failure that is not the one-list index
	w.Exec(`CREATE TRIGGER list_refused BEFORE INSERT ON shopping_lists BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	got := startList(w, w.Admin, week0)
	if got.StatusCode != 500 {
		t.Fatalf("%d %s", got.StatusCode, w.Body(got))
	}
	if n := countRows(w, "shopping_lists"); n != 0 {
		t.Fatalf("%d lists left", n)
	}
}
