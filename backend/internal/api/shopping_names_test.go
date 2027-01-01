package api_test

// A parent's corrections of the shopping list's names, kept for the next lists (issue #70, step 5).

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend/internal/bring"
)

// rename is a correction of the line of this name; nil goes back to the name as the recipe gives it.
func rename(t *testing.T, w *apitest.World, line string, to any) *http.Response {
	t.Helper()
	key := shoppingLine(t, shoppingList(t, w, w.Admin), line)["key"]
	return w.Do("PUT", "/api/shopping/names", fields{"key": key, "name": to}, w.Admin)
}

// beefWeek is a list with Entrecôtes, Rahm and Hörnli.
func beefWeek(t *testing.T, w *apitest.World) {
	t.Helper()
	recipe := createRecipe(t, w, w.Admin, "Entrecôte", fields{"ingredients": []any{
		fields{"amount": 4, "unit": nil, "name": "Entrecôtes vom Rind"},
		fields{"amount": 2, "unit": "dl", "name": "Vollrahm"},
		fields{"amount": 400, "unit": "g", "name": "Hörnli"},
	}})
	planEntry(t, w, w.Admin, week0, "dinner", fields{"recipe_id": recipe["id"]})
	w.WantStatus(startList(w, w.Admin, week0), http.StatusOK)
}

func TestACorrectedNameIsKeptForTheNextList(t *testing.T) {
	w := newWorld(t)
	beefWeek(t, w)
	r := rename(t, w, "Entrecôtes", "  Rindfleisch ")
	w.WantStatus(r, http.StatusOK)
	line := shoppingLine(t, w.JSON(r), "Rindfleisch")
	wantAmounts(t, line, amt(4, nil))
	if from := line["renamed_from"].([]any); !slices.Equal(from, []any{"Entrecôtes"}) {
		t.Errorf("renamed_from %v", from)
	}
	if from := shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli")["renamed_from"].([]any); len(from) != 0 {
		t.Errorf("Hörnli is renamed from %v", from)
	}
	w.Do("DELETE", "/api/shopping", nil, w.Admin)
	w.WantStatus(startList(w, w.Admin, week0), http.StatusOK)
	list := shoppingList(t, w, w.Admin)
	if !hasLine(list, "Rindfleisch") || hasLine(list, "Entrecôtes") {
		t.Errorf("the next list: %v", list["lines"])
	}
	// Bring! gets the new name
	setupBring(t, w, w.Admin)
	w.WantStatus(sendList(w, w.Admin, list), http.StatusOK)
	if got := sent(w); len(got) != 1 || !slices.ContainsFunc(got[0].Items, func(i bring.Item) bool { return i.Name == bring.ArticleID("Rindfleisch") }) {
		t.Errorf("sent %+v", got)
	}
}

func TestACorrectionIsTakenBack(t *testing.T) {
	w := newWorld(t)
	beefWeek(t, w)
	w.WantStatus(rename(t, w, "Entrecôtes", "Rindfleisch"), http.StatusOK)
	w.WantStatus(rename(t, w, "Rindfleisch", nil), http.StatusOK)
	list := shoppingList(t, w, w.Admin)
	if from := shoppingLine(t, list, "Entrecôtes")["renamed_from"].([]any); len(from) != 0 {
		t.Errorf("still renamed from %v", from)
	}
	// By typing the old name, too; and "Rindfleisch" itself was never corrected
	w.WantStatus(rename(t, w, "Entrecôtes", "Rindfleisch"), http.StatusOK)
	w.WantStatus(rename(t, w, "Rindfleisch", "Entrecôtes"), http.StatusOK)
	w.Do("POST", "/api/shopping/extras", fields{"name": "Rindfleisch"}, w.Admin)
	list = shoppingList(t, w, w.Admin)
	if !hasLine(list, "Entrecôtes") || !hasLine(list, "Rindfleisch") {
		t.Errorf("%v", list["lines"])
	}
}

// A dropped line stays dropped under its new name; joining another line, that one's choice counts.
func TestACorrectionKeepsTheChoice(t *testing.T) {
	w := newWorld(t)
	beefWeek(t, w)
	dropLine(w, w.Admin, t, "Entrecôtes")
	w.WantStatus(rename(t, w, "Entrecôtes", "Rindfleisch"), http.StatusOK)
	if shoppingLine(t, shoppingList(t, w, w.Admin), "Rindfleisch")["buy"] != false {
		t.Error("the dropped line is bought after renaming it")
	}
	w.WantStatus(rename(t, w, "Rindfleisch", nil), http.StatusOK)
	if shoppingLine(t, shoppingList(t, w, w.Admin), "Entrecôtes")["buy"] != false {
		t.Error("the dropped line is bought after taking its name back")
	}
	w.WantStatus(rename(t, w, "Entrecôtes", "Hörnli"), http.StatusOK)
	line := shoppingLine(t, shoppingList(t, w, w.Admin), "Hörnli")
	if line["buy"] != true {
		t.Error("joining a dropped line dropped the Hörnli")
	}
	wantAmounts(t, line, amt(4, nil), amt(400, "g"))
}

// A free item of the old name joins the corrected line, and is bought.
func TestAFreeItemFollowsTheCorrection(t *testing.T) {
	w := newWorld(t)
	beefWeek(t, w)
	w.WantStatus(rename(t, w, "Entrecôtes", "Rindfleisch"), http.StatusOK)
	dropLine(w, w.Admin, t, "Rindfleisch")
	w.WantStatus(w.Do("POST", "/api/shopping/extras", fields{"name": "Entrecôtes", "amount": "1 Pack"}, w.Admin), http.StatusOK)
	line := shoppingLine(t, shoppingList(t, w, w.Admin), "Rindfleisch")
	if line["buy"] != true || len(line["extras"].([]any)) != 1 {
		t.Errorf("%v", line)
	}
}

func TestCorrectionsRefused(t *testing.T) {
	w := newWorld(t)
	put := func(key, name any) *http.Response {
		return w.Do("PUT", "/api/shopping/names", fields{"key": key, "name": name}, w.Admin)
	}
	w.WantStatus(put("x", "Y"), http.StatusNotFound)
	beefWeek(t, w)
	w.WantStatus(rename(t, w, "Hörnli", "  "), http.StatusUnprocessableEntity)
	w.WantStatus(rename(t, w, "Hörnli", strings.Repeat("x", 101)), http.StatusUnprocessableEntity)
	// A line that has gone meanwhile
	w.WantStatus(put("gibtsnicht", "Y"), http.StatusConflict)
}

func TestTheNamesBringKnows(t *testing.T) {
	w := newWorld(t)
	r := w.Get("/api/shopping/articles", w.Admin)
	w.WantStatus(r, http.StatusOK)
	names := w.JSON(r)["names"].([]any)
	if len(names) < 300 || !slices.Contains(names, any("Randen")) || slices.Contains(names, any("Rote Bete")) {
		t.Errorf("%d names", len(names))
	}
}
