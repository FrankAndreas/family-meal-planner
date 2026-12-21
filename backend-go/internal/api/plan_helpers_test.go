package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

// setToday is the `today` fixture: today at home is this day (the clock stands at noon UTC of it).
func setToday(w *apitest.World, day string) {
	at, err := time.Parse("2006-01-02", day)
	if err != nil {
		panic(err)
	}
	w.Clock.Set(at.Add(12 * time.Hour))
}

// newWorld is a world whose "today" is Friday 2026-10-30, as the Python fixture has it.
func newWorld(t *testing.T, options ...apitest.Option) *apitest.World {
	w := apitest.New(t, options...)
	setToday(w, "2026-10-30")
	return w
}

// planEntry is helpers.plan: an entry is added (201) and answered as JSON.
func planEntry(t *testing.T, w *apitest.World, as *apitest.Person, day, slot string, more fields) map[string]any {
	t.Helper()
	body := fields{"date": day, "slot": slot}
	for k, v := range more {
		body[k] = v
	}
	r := w.Do(http.MethodPost, "/api/plan/entries", body, as)
	w.WantStatus(r, http.StatusCreated)
	return w.JSON(r)
}

func entryPath(entry map[string]any) string {
	return "/api/plan/entries/" + itoa(int64(entry["id"].(float64)))
}

// week reads the plan from a path.
func week(w *apitest.World, as *apitest.Person, path string) map[string]any {
	return w.JSON(w.Get(path, as))
}

// parseUTC reads "2026-12-20 23:30" as UTC.
func parseUTC(text string) (time.Time, error) {
	return time.ParseInLocation("2006-01-02 15:04", text, time.UTC)
}
