package api_test

// tests/test_settings.py

import (
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

var staples = []any{"Salz", "Pfeffer", "Öl", "Wasser", "Zucker", "Mehl", "Bouillon"}

func settingsOf(size, week float64, staples []any) map[string]any {
	return map[string]any{"family_size": size, "week_start": week, "staples": staples}
}

func TestDefaults(t *testing.T) {
	w := apitest.New(t)
	got := w.JSON(w.Get("/api/settings", w.Admin))
	if want := settingsOf(4, 5, staples); !reflect.DeepEqual(got, want) {
		t.Fatalf("settings = %v, want %v", got, want)
	}
}

func TestParentChangesSettings(t *testing.T) {
	w := apitest.New(t)
	got := w.JSON(w.Do("PATCH", "/api/settings", map[string]any{"week_start": 0}, w.Admin))
	if want := settingsOf(4, 0, staples); !reflect.DeepEqual(got, want) {
		t.Fatalf("patched = %v, want %v", got, want)
	}
	if got := w.JSON(w.Get("/api/settings", w.Admin))["week_start"]; got != 0.0 {
		t.Fatalf("week_start = %v", got)
	}
}

func TestChildReadsButCannotChange(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	kid := w.Child("Lena")
	w.WantStatus(w.Get("/api/settings", kid), 200)
	w.WantError(w.Do("PATCH", "/api/settings", map[string]any{"family_size": 2}, kid), 403, "parents_only")
	w.WantError(w.Do("PATCH", "/api/settings", map[string]any{"staples": []string{}}, kid), 403, "parents_only")
}

func TestNeedsLogin(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Get("/api/settings", nil), 401)
}

func TestRanges(t *testing.T) {
	w := apitest.New(t)
	for _, body := range []map[string]any{{"family_size": 0}, {"family_size": 21}, {"week_start": 7}, {"week_start": -1}} {
		if r := w.Do("PATCH", "/api/settings", body, w.Admin); r.StatusCode != 422 {
			t.Errorf("%v: %d %s", body, r.StatusCode, w.Body(r))
		}
	}
	// The ends are in
	for _, body := range []map[string]any{{"family_size": 1}, {"family_size": 20}, {"week_start": 0}, {"week_start": 6}} {
		if r := w.Do("PATCH", "/api/settings", body, w.Admin); r.StatusCode != 200 {
			t.Errorf("%v: %d %s", body, r.StatusCode, w.Body(r))
		}
	}
}

func TestParentEditsStaples(t *testing.T) {
	w := apitest.New(t)
	empty := w.Do("PATCH", "/api/settings", map[string]any{"staples": []string{" Butter ", "salz", "Salz", ""}}, w.Admin)
	w.WantStatus(empty, 422)
	if got := w.JSON(w.Get("/api/settings", w.Admin))["staples"]; !reflect.DeepEqual(got, staples) {
		t.Fatalf("a refused change changed the staples: %v", got)
	}
	r := w.Do("PATCH", "/api/settings", map[string]any{"staples": []string{" Butter ", "salz", "Salz"}}, w.Admin)
	want := []any{"Butter", "salz"}
	if got := w.JSON(r)["staples"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("staples = %v", got)
	}
	if got := w.JSON(w.Get("/api/settings", w.Admin))["staples"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("staples read back = %v", got)
	}
	// Stored as Python's json.dumps writes them: ", " between the words, \u escapes
	w.WantStatus(w.Do("PATCH", "/api/settings", map[string]any{"staples": []string{"Öl", "Mehl"}}, w.Admin), 200)
	var stored string
	if err := w.DB.QueryRow("SELECT staples FROM settings").Scan(&stored); err != nil || stored != `["\u00d6l", "Mehl"]` {
		t.Fatalf("stored staples = %q, %v", stored, err)
	}
}

// Limits of the staples: 50 words of 40 characters, trimmed afterwards (a longer word is refused before it is trimmed)
func TestStapleLimits(t *testing.T) {
	w := apitest.New(t)
	long := func(n int) string { return string(slices.Repeat([]rune("ä"), n)) }
	words := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = long(1) + string(rune('a'+i%26)) + string(rune('a'+i/26))
		}
		return out
	}
	for length, status := range map[int]int{41: 422, 40: 200} {
		if r := w.Do("PATCH", "/api/settings", map[string]any{"staples": []string{long(length)}}, w.Admin); r.StatusCode != status {
			t.Errorf("a word of %d characters: %d %s", length, r.StatusCode, w.Body(r))
		}
	}
	if r := w.Do("PATCH", "/api/settings", map[string]any{"staples": words(51)}, w.Admin); r.StatusCode != 422 {
		t.Errorf("51 words: %d %s", r.StatusCode, w.Body(r))
	}
	if r := w.Do("PATCH", "/api/settings", map[string]any{"staples": words(50)}, w.Admin); r.StatusCode != 200 {
		t.Errorf("50 words: %d %s", r.StatusCode, w.Body(r))
	}
	// null leaves a setting as it is
	r := w.Do("PATCH", "/api/settings", map[string]any{"family_size": nil, "staples": nil, "week_start": 1}, w.Admin)
	w.WantStatus(r, 200)
	if got := w.JSON(r); got["family_size"] != 4.0 || got["week_start"] != 1.0 || len(got["staples"].([]any)) != 50 {
		t.Errorf("after nulls: %v", got)
	}
}

// Keys are matched exactly (Pydantic's are): Go's JSON would fold case and Unicode, so the middleware drops the others.
func TestKeysMatchExactly(t *testing.T) {
	w := apitest.New(t)
	patch := func(body string) {
		t.Helper()
		w.WantStatus(w.SendRaw("PATCH", "/api/settings", body, w.Admin.Headers()), 200)
	}
	week := func() any { return w.JSON(w.Get("/api/settings", w.Admin))["week_start"] }
	patch(`{"Week_Start": 1}`)
	if got := week(); got != 5.0 {
		t.Fatalf("week_start = %v after Week_Start", got)
	}
	// Of a key sent twice the last counts; a key that only differs in case is another one
	patch(`{"week_start": 2, "WEEK_START": 3}`)
	if got := week(); got != 2.0 {
		t.Fatalf("week_start = %v, want 2", got)
	}
	patch(`{"week_start": 4, "week_start": 6}`)
	if got := week(); got != 6.0 {
		t.Fatalf("week_start = %v, want 6", got)
	}
	patch(`{"ſtaples": ["X"]}`)
	if got := w.JSON(w.Get("/api/settings", w.Admin))["staples"]; !reflect.DeepEqual(got, staples) {
		t.Fatalf("staples = %v", got)
	}
	// An unknown key next to a refused value doesn't hide it
	w.WantStatus(w.SendRaw("PATCH", "/api/settings", `{"Family_Size": 1, "family_size": 0}`, w.Admin.Headers()), 422)
}

// A body that isn't said to be JSON, or isn't UTF-8, counts as no body: 422 as in FastAPI, not Huma's 415.
func TestABodyThatIsNoJsonIs422(t *testing.T) {
	w := apitest.New(t)
	for name, c := range map[string]struct{ contentType, body string }{
		"text/plain":   {"text/plain", `{"week_start": 1}`},
		"no type":      {"", `{"week_start": 1}`},
		"not UTF-8":    {"application/json", "{\"staples\": [\"\xff\"]}"},
		"vendor +json": {"application/vnd.x+json", `{"week_start": 1}`},
	} {
		headers := w.Admin.Headers()
		headers["Content-Type"] = c.contentType
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(c.body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if c.contentType == "" {
			req.Header.Del("Content-Type")
		}
		want := 422
		if name == "vendor +json" {
			want = 200
		}
		if r := w.Serve(req); r.StatusCode != want {
			t.Errorf("%s: %d %s, want %d", name, r.StatusCode, w.Body(r), want)
		}
	}
}
