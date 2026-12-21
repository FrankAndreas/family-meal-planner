package api_test

// The Swissmilk search (tests/test_swissmilk_api.py). The saved pages are the Python tests' own; no test reaches
// swissmilk.ch: the fetcher runs on the fake internet.

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/api"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
)

const gratinURL = "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"
const gratinTarget = "/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"
const searchTarget = "/de/suche/?q=Kartoffeln"

// site is a fake Swissmilk: the saved search page, and the saved Kartoffelgratin for every recipe link, and a small
// JPEG for every photo.
func site(t *testing.T, options ...apitest.Option) *apitest.World {
	w := newWorld(t, options...)
	search := htmlFile(t, "swissmilk-search.html")
	recipe := htmlFile(t, "swissmilk-recipe.html")
	html := map[string]string{"Content-Type": "text/html; charset=utf-8"}
	w.Internet.Dynamic("www.swissmilk.ch", func(target string) fetchtest.Response {
		if strings.HasPrefix(target, "/de/suche/") {
			return fetchtest.Response{Header: html, Body: search}
		}
		// Each recipe page is the gratin, under its own address
		return fetchtest.Response{Header: html, Body: recipe}
	})
	w.Internet.Dynamic("api.swissmilk.ch", func(string) fetchtest.Response {
		return fetchtest.Response{Header: map[string]string{"Content-Type": "image/jpeg"}, Body: apitest.JPEG(4, 4, 0, false)}
	})
	return w
}

func override(w *apitest.World, target string, r fetchtest.Response) {
	if r.Header == nil {
		r.Header = map[string]string{"Content-Type": "text/html; charset=utf-8"}
	}
	w.Internet.Add("www.swissmilk.ch", target, r)
}

func withBudget(d time.Duration) apitest.Option {
	return func(deps *api.Deps) { deps.SwissmilkBudget = d }
}

func swissmilkSearch(w *apitest.World, as *apitest.Person, mode string, have ...string) (int, []map[string]any, map[string]any) {
	r := w.Get("/api/use-up/swissmilk?"+haveQuery(mode, have...), as)
	if r.StatusCode != 200 {
		return r.StatusCode, nil, w.JSON(r)
	}
	return 200, w.List(r), nil
}

func found(t *testing.T, w *apitest.World, as *apitest.Person, mode string, have ...string) []map[string]any {
	t.Helper()
	status, list, body := swissmilkSearch(w, as, mode, have...)
	if status != 200 {
		t.Fatalf("got %d %v", status, body)
	}
	return list
}

func gratinOf(list []map[string]any) map[string]any {
	for _, r := range list {
		if r["url"] == gratinURL {
			return r
		}
	}
	return nil
}

func TestSearchRanksAndChecks(t *testing.T) {
	w := site(t)
	list := found(t, w, w.Admin, "use_up", "Kartoffeln")
	gratin := gratinOf(list)
	if gratin == nil || gratin["title"] != "Kartoffelgratin" || !reflect.DeepEqual(gratin["used"], []any{"Kartoffeln"}) {
		t.Fatalf("gratin = %v", gratin)
	}
	if !reflect.DeepEqual(gratin["missing"], []any{"Milch", "Rahm", "Muskatnuss", "Gruyère AOP"}) {
		t.Fatalf("missing = %v", gratin["missing"])
	}
	if !strings.HasPrefix(gratin["photo"].(string), "/api/use-up/swissmilk/photo/") {
		t.Fatalf("photo = %v", gratin["photo"])
	}
	if gratin["recipe_id"] != nil || gratin["waiting"] != false || len(list) != 12 {
		t.Fatalf("gratin = %v, %d results", gratin, len(list))
	}
}

func TestSwissmilkCookNowDropsTooManyMissing(t *testing.T) {
	w := site(t)
	if list := found(t, w, w.Admin, "cook_now", "Kartoffeln"); list == nil || len(list) != 0 {
		t.Fatalf("list = %v", list)
	}
}

func TestUnreadablePageIsSkipped(t *testing.T) {
	w := site(t)
	override(w, gratinTarget, fetchtest.Response{Body: []byte("<html></html>")})
	list := found(t, w, w.Admin, "use_up", "Kartoffeln")
	if gratinOf(list) != nil || len(list) != 11 {
		t.Fatalf("%d results", len(list))
	}
}

func TestSlowPageWithinBudget(t *testing.T) {
	w := site(t, withBudget(time.Second))
	override(w, gratinTarget, fetchtest.Response{Body: htmlFile(t, "swissmilk-recipe.html"), Delay: 3 * time.Second})
	started := time.Now()
	list := found(t, w, w.Admin, "use_up", "Kartoffeln")
	if time.Since(started) >= 2*time.Second {
		t.Fatalf("took %v", time.Since(started))
	}
	if gratinOf(list) != nil || len(list) != 11 {
		t.Fatalf("%d results", len(list))
	}
}

func TestSearchPageDown(t *testing.T) {
	w := site(t)
	override(w, searchTarget, fetchtest.Response{Status: 503})
	status, _, body := swissmilkSearch(w, w.Admin, "use_up", "Kartoffeln")
	if status != 502 || body["detail"] != "swissmilk_unreachable" {
		t.Fatalf("got %d %v", status, body)
	}
}

func TestAlreadyThere(t *testing.T) {
	w := site(t)
	french := "https://www.swissmilk.ch/fr/recettes-idees/recettes/LM_div_0812_03/gratin/"
	mine := createRecipe(t, w, w.Admin, defaultTitle, fields{"source_url": french})
	gratin := func() map[string]any {
		w.Clock.Advance(6 * time.Second)
		return gratinOf(found(t, w, w.Admin, "use_up", "Kartoffeln"))
	}
	if got := gratin(); got["recipe_id"] != mine["id"] {
		t.Fatalf("gratin = %v", got)
	}
	w.Do("DELETE", idPath(mine, ""), nil, w.Admin)
	if got := gratin(); got["recipe_id"] != nil {
		t.Fatalf("gratin = %v", got)
	}
	w.WantStatus(w.Do("POST", "/api/inbox/urls", fields{"url": gratinURL}, w.Child("Lena")), 201)
	if got := gratin(); got["waiting"] != true {
		t.Fatalf("gratin = %v", got)
	}
}

func TestPhotoOnlyForHandedOutKeys(t *testing.T) {
	w := site(t)
	gratin := gratinOf(found(t, w, w.Admin, "use_up", "Kartoffeln"))
	photo := w.Get(gratin["photo"].(string), w.Admin)
	w.WantStatus(photo, 200)
	if photo.Header.Get("Content-Type") != "image/jpeg" || photo.Header.Get("Cache-Control") != "private, max-age=86400" {
		t.Fatalf("headers = %v", photo.Header)
	}
	if body := w.Body(photo); len(body) < 3 || body[0] != 0xff || body[1] != 0xd8 {
		t.Fatalf("not a JPEG: %d bytes", len(body))
	}
	w.WantError(w.Get("/api/use-up/swissmilk/photo/0000000000000000", w.Admin), 404, "not_found")
	w.WantStatus(w.Send("GET", gratin["photo"].(string), nil), 401)
}

func TestOneSearchPer5Seconds(t *testing.T) {
	w := site(t)
	if status, _, _ := swissmilkSearch(w, w.Admin, "use_up", "Kartoffeln"); status != 200 {
		t.Fatalf("status %d", status)
	}
	status, _, body := swissmilkSearch(w, w.Admin, "use_up", "Kartoffeln")
	if status != 429 || body["detail"] != "too_many_searches" {
		t.Fatalf("got %d %v", status, body)
	}
	if status, _, _ := swissmilkSearch(w, w.Child("Lena"), "use_up", "Kartoffeln"); status != 200 {
		t.Fatalf("Lena: %d", status)
	}
	// Five seconds later it is their turn again
	w.Clock.Advance(5 * time.Second)
	if status, _, _ := swissmilkSearch(w, w.Admin, "use_up", "Kartoffeln"); status != 200 {
		t.Fatalf("after the gap: %d", status)
	}
}

// The AI of a world that gave none fails the test when called: the search never asks it.
func TestNoAICalled(t *testing.T) {
	w := site(t)
	if status, _, _ := swissmilkSearch(w, w.Admin, "use_up", "Kartoffeln"); status != 200 {
		t.Fatalf("status %d", status)
	}
}

func TestNothingTypedAsksNobody(t *testing.T) {
	w := site(t)
	if list := found(t, w, w.Admin, "use_up", " "); list == nil || len(list) != 0 {
		t.Fatalf("list = %v", list)
	}
	if got := w.Internet.Links(); len(got) != 0 {
		t.Fatalf("the web was asked: %v", got)
	}
	// A blank search doesn't use up the person's turn
	found(t, w, w.Admin, "use_up", "Kartoffeln")
}

func TestSlowSearchPageWithinBudget(t *testing.T) {
	w := site(t, withBudget(time.Second))
	override(w, searchTarget, fetchtest.Response{Body: htmlFile(t, "swissmilk-search.html"), Delay: 3 * time.Second})
	started := time.Now()
	status, _, body := swissmilkSearch(w, w.Admin, "use_up", "Kartoffeln")
	if time.Since(started) >= 2*time.Second {
		t.Fatalf("took %v", time.Since(started))
	}
	if status != 502 || body["detail"] != "swissmilk_unreachable" {
		t.Fatalf("got %d %v", status, body)
	}
}

func TestSwissmilkNeedsLoginAndFewWords(t *testing.T) {
	w := site(t)
	w.WantStatus(w.Send("GET", "/api/use-up/swissmilk?have=Kartoffeln", nil), 401)
	var many []string
	for n := 0; n < 21; n++ {
		many = append(many, "x"+itoa(int64(n)))
	}
	w.WantStatus(w.Get("/api/use-up/swissmilk?"+haveQuery("", many...), w.Admin), 422)
	// A comma is no separator: one word
	w.WantStatus(w.Get("/api/use-up/swissmilk?have="+url.QueryEscape("Lauch,Rahm"), w.Admin), 200)
}
