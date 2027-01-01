package api_test

import (
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend/internal/config"
)

// GET /api/wall: the menu of today and tomorrow for the family hub's screen on the wall, by a key instead of a login
// (family-hub's spec 2027-01-01 wall today). Invented data; today is 2026-10-30.

const wallKey = "wall-test-key"

var theWall = apitest.Headers{"X-Wall-Key": wallKey}

func withWallKey() apitest.Option {
	return apitest.WithSettings(func(s *config.Settings) { s.WallKey = wallKey })
}

func wallMenu(t *testing.T, w *apitest.World, want string) {
	t.Helper()
	r := w.Send("GET", "/api/wall", nil, theWall)
	w.WantStatus(r, 200)
	if got := strings.TrimSpace(string(w.Body(r))); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestWallShowsTheMenu(t *testing.T) {
	w := newWorld(t, withWallKey())
	wallMenu(t, w, `{"days":[{"date":"2026-10-30","meals":[]},{"date":"2026-10-31","meals":[]}]}`)

	r := createRecipe(t, w, w.Admin, defaultTitle)
	planEntry(t, w, w.Admin, "2026-10-30", "dinner", fields{"recipe_id": r["id"]})
	planEntry(t, w, w.Admin, "2026-10-30", "lunch", fields{"note": "Resten"})
	planEntry(t, w, w.Admin, "2026-10-31", "dinner", fields{"note": "Pizza"})
	planEntry(t, w, w.Admin, "2026-10-29", "dinner", fields{"note": "Gestern"})
	planEntry(t, w, w.Admin, "2026-11-01", "dinner", fields{"note": "Übermorgen"})
	// A recipe deleted since is still what there is to eat
	w.WantStatus(w.Do("DELETE", idPath(r, ""), nil, w.Admin), 204)
	title := r["title"].(string)
	wallMenu(t, w, `{"days":[{"date":"2026-10-30","meals":[{"slot":"lunch","title":"Resten"},{"slot":"dinner","title":"`+title+
		`"}]},{"date":"2026-10-31","meals":[{"slot":"dinner","title":"Pizza"}]}]}`)
}

// 23:30 UTC on 2026-12-20 is the 21st at home
func TestWallsDayIsTheFamilys(t *testing.T) {
	w := newWorld(t, withWallKey())
	at, err := parseUTC("2026-12-20 23:30")
	if err != nil {
		t.Fatal(err)
	}
	w.Clock.Set(at)
	wallMenu(t, w, `{"days":[{"date":"2026-12-21","meals":[]},{"date":"2026-12-22","meals":[]}]}`)
}

func TestWallNeedsTheKeyAtHome(t *testing.T) {
	w := newWorld(t, withWallKey())
	for _, h := range []apitest.Headers{{}, {"X-Wall-Key": ""}, {"X-Wall-Key": "wall-test-kez"}, theWall.With(apitest.OutsideIP), apitest.Cookie(apitest.Admin, true)} {
		w.WantError(w.Send("GET", "/api/wall", nil, h), 403, "wall_key")
	}
	// Without a key of its own the planner gives nobody anything, an empty key included
	off := newWorld(t)
	for _, h := range []apitest.Headers{{}, {"X-Wall-Key": ""}, theWall} {
		off.WantError(off.Send("GET", "/api/wall", nil, h), 404, "wall_off")
	}
}
