package api_test

// Logging in through the family hub, and the people the hub gives the planner (spec 2026-10-30): tests/test_hub_login.py.
// Invented people.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/people"
)

// Logging in

func TestNoLogin401(t *testing.T) {
	w := apitest.New(t)
	r := me(w, nil)
	w.WantError(r, 401, "not_logged_in")
	if got := r.Header.Get("WWW-Authenticate"); got != "Bearer" {
		t.Fatalf("WWW-Authenticate = %q", got)
	}
}

func TestUnknownToken401(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Send("GET", "/api/me", nil, apitest.Bearer("tok-nobody")), 401)
}

func TestCookieLoginNeedsTheHeaderForChanges(t *testing.T) {
	w := apitest.New(t)
	cookie := apitest.Cookie(admin, false)
	if got := w.JSON(w.Send("GET", "/api/me", nil, cookie))["name"]; got != admin {
		t.Fatalf("name = %v", got)
	}
	// Another site could make the browser send the cookie, but not this header (the test route stands in for
	// POST /api/recipes, which a later part adds)
	w.WantError(w.Send("POST", apitest.ChangeRoute, nil, cookie), 403, "csrf")
	w.WantStatus(w.Send("POST", apitest.ChangeRoute, nil, apitest.Cookie(admin, true)), 200)
}

func TestNoAccess403(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Max", "PARENT", fakehub.NoAccess())
	w.WantError(w.Send("GET", "/api/me", nil, apitest.Bearer(fakehub.Token("Max"))), 403, "no_access")
}

func TestHubDown503(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	w.Hub.Down(true)
	w.Client.Forget(nil)
	w.WantError(me(w, w.Admin), 503, "hub_unavailable")
}

func TestNoLoginThroughTheTunnel(t *testing.T) {
	w := apitest.New(t)
	// Home only: Cloudflare sets this on everything through its tunnel (only the recipe mails come that way)
	w.WantStatus(w.Send("GET", "/api/me", nil, w.Admin.Headers().With(apitest.OutsideIP)), 401)
}

func TestHubLoginUrl(t *testing.T) {
	w := apitest.New(t)
	t.Setenv("HUB_PUBLIC_URL", "https://home.local.example.ch")
	got := w.JSON(w.Get("/api/hub", nil))
	if len(got) != 2 || got["login_url"] != "https://home.local.example.ch" ||
		got["logout_url"] != "https://home.local.example.ch/logout" {
		t.Fatalf("hub = %v", got)
	}
}

func TestRemovedEndpoints(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	gone := func(r *http.Response) {
		t.Helper()
		if r.StatusCode != 404 && r.StatusCode != 405 {
			t.Errorf("got %d %s, want 404 or 405", r.StatusCode, w.Body(r))
		}
	}
	gone(w.Send("POST", "/api/token", map[string]any{"name": admin, "pin": "1234"}))
	gone(w.Do("POST", "/api/users", map[string]any{"name": "X", "pin": "1234"}, w.Admin))
	gone(w.Do("POST", "/api/me/pin", map[string]any{"current_pin": "1", "new_pin": "2"}, w.Admin))
	gone(w.Do("PATCH", "/api/me", map[string]any{"language": "en"}, w.Admin))
	gone(w.Send("GET", "/api/users/public", nil))
	gone(w.Do("PATCH", "/api/users/1", map[string]any{"name": "Boss"}, w.Admin))
	gone(w.Do("POST", "/api/users/1/pin", map[string]any{"pin": "9999"}, w.Admin))
}

// The people from the hub

func TestExistingRowLinkedAtTheSwitch(t *testing.T) {
	w := apitest.New(t)
	before := user(t, w, admin)
	if before.HubID != nil {
		t.Fatalf("hub_id before the first login = %d", *before.HubID)
	}
	w.Login(w.Admin)
	after := user(t, w, admin)
	hubAdmin, _ := w.Hub.Person(admin)
	if after.ID != before.ID || after.HubID == nil || *after.HubID != int64(hubAdmin.ID) {
		t.Fatalf("row = %+v, was %+v; hub id %d", after, before, hubAdmin.ID)
	}
}

func TestOldRowsLinkedByNameOnlyAtTheSwitch(t *testing.T) {
	w := apitest.New(t)
	w.Exec(`INSERT INTO users (name, name_key, role, is_active, created_at)
		VALUES ('Beat', 'beat', 'PARENT', 1, '2026-10-30 12:00:00.000000')`)
	w.Login(w.Admin)
	// Later, someone new with that name is a new person, not the old row and its stars
	w.Hub.Add("Beat", "PARENT")
	beat := w.Login(&apitest.Person{Name: "Beat", Role: "PARENT"})
	hubBeat, _ := w.Hub.Person("Beat")
	var n int
	var name string
	if err := w.DB.QueryRow("SELECT count(*), max(name) FROM users WHERE hub_id = ?", hubBeat.ID).Scan(&n, &name); err != nil || n != 1 || name != "Beat" {
		t.Fatalf("rows of Beat in the hub: %d %q, %v", n, name, err)
	}
	var active bool
	if err := w.DB.QueryRow("SELECT is_active FROM users WHERE hub_id IS NULL").Scan(&active); err != nil || active {
		t.Fatalf("the old row: active %v, %v", active, err)
	}
	if beat.ID == 2 {
		t.Fatal("the new Beat took over the old row")
	}
}

func TestNameLinkNeedsTheSameRole(t *testing.T) {
	w := apitest.New(t)
	w.Exec(`INSERT INTO users (name, name_key, role, is_active, created_at)
		VALUES ('Kid', 'kid', 'CHILD', 1, '2026-10-30 12:00:00.000000')`)
	w.Hub.Add("Kid", "PARENT")
	w.Login(w.Admin)
	var role string
	if err := w.DB.QueryRow("SELECT role FROM users WHERE name_key LIKE 'kid%' AND hub_id IS NULL").Scan(&role); err != nil || role != "CHILD" {
		t.Fatalf("the old Kid: %q, %v", role, err)
	}
}

func TestNewPersonNameRoleLanguageFromTheHub(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Lena", "CHILD", fakehub.Language("en"))
	lena := &apitest.Person{Name: "Lena"}
	found := w.JSON(me(w, lena))
	if found["name"] != "Lena" || found["role"] != "CHILD" || found["language"] != "en" || found["language_chosen"] != true {
		t.Fatalf("me = %v", found)
	}
}

func TestMeHasWhatThePageNeeds(t *testing.T) {
	w := apitest.New(t)
	got := w.JSON(me(w, w.Admin))
	for key, want := range map[string]any{
		"id": 1.0, "name": admin, "role": "PARENT", "language": "de", "language_chosen": true, "theme": "aurora", "email": nil,
	} {
		if v, ok := got[key]; !ok || v != want {
			t.Errorf("me[%q] = %v (%v), want %v", key, v, ok, want)
		}
	}
	if len(got) != 7 {
		t.Errorf("me = %v", got)
	}
}

func TestThemeFollowsTheHub(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Lena", "CHILD")
	lena := &apitest.Person{Name: "Lena"}
	if got := w.JSON(me(w, lena))["theme"]; got != "aurora" {
		t.Fatalf("theme = %v", got)
	}
	// Passed on as the hub sends it: the page decides what it can show
	w.Hub.SetTheme("Lena", "daely")
	if got := w.JSON(me(w, lena))["theme"]; got != "daely" {
		t.Fatalf("theme = %v", got)
	}
}

func TestRenameAndRoleFollowTheHub(t *testing.T) {
	w := apitest.New(t)
	lena := w.Child("Lena")
	w.Hub.Rename("Lena", "Lea")
	w.Hub.SetRole("Lea", "PARENT")
	found := w.JSON(me(w, &apitest.Person{Name: "Lea"}))
	if found["id"] != float64(lena.ID) || found["name"] != "Lea" || found["role"] != "PARENT" {
		t.Fatalf("me = %v (was %d)", found, lena.ID)
	}
}

func TestDemotedParentLosesRightsAtOnce(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	mia := w.Parent("Mia")
	w.WantStatus(w.Get("/api/users", mia), 200)
	w.Hub.SetRole("Mia", "CHILD")
	w.WantStatus(w.Get("/api/users", mia), 403)
}

func TestChildrenDontListPeople(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	w.WantError(w.Get("/api/users", lena), 403, "parents_only")
}

// Removed in the hub: hidden with their data, until a parent deletes it

func TestRemovedPersonHiddenAndBack(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	w.RemoveFromHub(lena)
	if contains(names(w, "/api/users", w.Admin), "Lena") {
		t.Fatal("Lena is still listed")
	}
	if got := names(w, "/api/users/removed", w.Admin); len(got) != 1 || got[0] != "Lena" {
		t.Fatalf("removed = %v", got)
	}
	w.Hub.GiveAccess("Lena")
	if !contains(names(w, "/api/users", w.Admin), "Lena") {
		t.Fatal("Lena is not back")
	}
}

// The stars of a removed person (the rows) stay: the average they count in is the recipes' (a later part).
func TestStarsOfARemovedPersonKeepCounting(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	w.Exec(`INSERT INTO recipes (id, title, servings, steps, tags, notes, source_kind, created_at, updated_at)
		VALUES (1, 'Älplermagronen', 4, '[]', '[]', '', 'manual', '2026-10-30 12:00:00.000000', '2026-10-30 12:00:00.000000')`)
	for _, r := range []struct {
		user  int64
		stars int
	}{{w.Admin.ID, 2}, {lena.ID, 4}} {
		w.Exec(`INSERT INTO ratings (recipe_id, user_id, stars, updated_at) VALUES (1, ?, ?, '2026-10-30 12:00:00.000000')`, r.user, r.stars)
	}
	w.RemoveFromHub(lena)
	w.Get("/api/users", w.Admin)
	var avg float64
	if err := w.DB.QueryRow("SELECT avg(stars) FROM ratings WHERE recipe_id = 1").Scan(&avg); err != nil || avg != 3.0 {
		t.Fatalf("average = %v, %v", avg, err)
	}
}

func TestOnlyRemovedPeopleAreDeleted(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	path := "/api/users/" + itoa(lena.ID)
	refused := w.Do("DELETE", path, nil, w.Admin)
	w.WantError(refused, 409, "still_in_hub")
	w.RemoveFromHub(lena)
	w.Get("/api/users", w.Admin)
	w.WantStatus(w.Do("DELETE", path, nil, w.Admin), 204)
	if got := w.List(w.Get("/api/users/removed", w.Admin)); len(got) != 0 {
		t.Fatalf("removed = %v", got)
	}
	w.WantError(w.Do("DELETE", path, nil, w.Admin), 404, "user_not_found")
}

// A removed person's address is no longer the hub's to share: the recipe mails (a later part) refuse it.
func TestRemovedPersonLosesTheAddress(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	w.ConfirmEmail(lena, "Lena@Example.ch")
	if got := user(t, w, "Lena").Email; got == nil || *got != "lena@example.ch" {
		t.Fatalf("the address kept: %v", got)
	}
	w.RemoveFromHub(lena)
	w.Get("/api/users", w.Admin)
	if got := user(t, w, "Lena").Email; got != nil {
		t.Fatalf("the address of a removed person: %q", *got)
	}
	if got := w.JSON(w.Get("/api/me", w.Admin))["email"]; got != nil {
		t.Fatalf("Admin's address: %v", got)
	}
}

func TestDefaultLanguageForTheNoAccessPage(t *testing.T) {
	w := apitest.New(t, apitest.WithSettings(func(s *config.Settings) { s.DefaultLanguage = "en" }))
	got := w.JSON(w.Get("/api/config", nil))
	if len(got) != 1 || got["default_language"] != "en" {
		t.Fatalf("config = %v", got)
	}
	// A person without a language of their own sees it
	w.Hub.Add("Lena", "CHILD", fakehub.Language("fr"))
	found := w.JSON(me(w, &apitest.Person{Name: "Lena"}))
	if found["language"] != "en" || found["language_chosen"] != false {
		t.Fatalf("me = %v", found)
	}
}

func TestThePeopleListAsksTheHubNow(t *testing.T) {
	// A parent opening the family list sees the hub's current state, not the one of up to a minute ago
	w := apitest.New(t)
	w.Login(w.Admin)
	w.Child("Lena")
	w.Hub.DiscardAccess("Lena") // changed in the hub, without the app hearing about it
	if contains(names(w, "/api/users", w.Admin), "Lena") {
		t.Fatal("Lena is still listed")
	}
	if got := names(w, "/api/users/removed", w.Admin); len(got) != 1 || got[0] != "Lena" {
		t.Fatalf("removed = %v", got)
	}
}

func TestTheListsAre503WhenTheHubDoesntAnswer(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	w.Client.Transport = peopleDown(w, nil)
	w.WantError(w.Get("/api/users", w.Admin), 503, "hub_unavailable")
	w.People.Forget()
	w.WantError(w.Get("/api/users/removed", w.Admin), 503, "hub_unavailable")
}

// App integration review 2026-11-07: someone who only opens the planner never opens the hub, which renews a login. In
// its last week the hub says so, and the page sends the browser through the hub once (frontend api.ts)
func TestALoginInItsLastWeekIsRenewedThroughTheHub(t *testing.T) {
	w := apitest.New(t)
	if _, sent := me(w, w.Admin).Header["X-Hub-Renew"]; sent {
		t.Fatal("X-Hub-Renew sent for a fresh login")
	}
	w.Hub.Renewing(admin)
	w.Client.Forget(nil)
	if got := me(w, w.Admin).Header.Get("X-Hub-Renew"); got != "1" {
		t.Fatalf("X-Hub-Renew = %q", got)
	}
}

// The hub's renewal request goes only with an answer that went well.
func TestTheRenewHeaderGoesOnlyWithAnswersThatWentWell(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Renewing(admin)
	w.Client.Forget(nil)
	refused := w.Do("POST", apitest.RefuseRoute, nil, w.Admin)
	w.WantStatus(refused, 409)
	if got := refused.Header.Values("X-Hub-Renew"); len(got) != 0 {
		t.Fatalf("X-Hub-Renew on a 409: %v", got)
	}
	if got := me(w, w.Admin).Header.Get("X-Hub-Renew"); got != "1" {
		t.Fatalf("X-Hub-Renew on a 200 = %q, want 1", got)
	}
	// ... also not with the guard of the parents' routes
	w.Child("Lena")
	w.Hub.Renewing(admin, "Lena")
	w.Client.Forget(nil)
	forbidden := w.Do("PATCH", "/api/settings", map[string]any{"week_start": 0}, &apitest.Person{Name: "Lena"})
	w.WantError(forbidden, 403, "parents_only")
	if got := forbidden.Header.Values("X-Hub-Renew"); len(got) != 0 {
		t.Fatalf("X-Hub-Renew on a 403: %v", got)
	}
}

// App integration review 2026-11-07: a hub that stops answering just as someone's role changed is a 503, not an error 500
func TestHubGoneWhileTheRoleChanges(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	mama := w.Parent("Mama")
	w.Hub.SetRole("Mama", "CHILD")
	if err := refresh(w, admin, false); err != nil {
		t.Fatal(err)
	}
	w.Client.Transport = peopleDown(w, nil)
	w.Exec("UPDATE users SET role = 'PARENT' WHERE name = 'Mama'")
	w.WantError(me(w, mama), 503, "hub_unavailable")
}

// App integration review 2026-11-07 (as in the budget app): the first requests of someone given access come together;
// the one that finds another refreshing waits for it instead of answering "no access"
func TestANewPersonsRequestsAtTheSameMoment(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Mia", "CHILD")
	entered, release := holdPeople(w)
	other := make(chan error)
	go func() { other <- refresh(w, "Mia", true) }()
	<-entered
	time.AfterFunc(200*time.Millisecond, release)
	r := me(w, &apitest.Person{Name: "Mia"})
	if err := <-other; err != nil {
		t.Fatal(err)
	}
	w.WantStatus(r, 200)
}

// Requests go on with the people kept here instead of each waiting for a hub that is down.
func TestAHubThatDoesntAnswerIsAskedAgainOnlyAfterAPause(t *testing.T) {
	w := apitest.New(t)
	asked := 0
	now := time.Unix(1000, 0)
	w.Client.Transport = peopleDown(w, &asked)
	w.People.IntervalNow = func() time.Time { return now }
	if err := refresh(w, admin, false); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if err := refresh(w, admin, false); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
	now = now.Add((people.BackoffSeconds + 1) * time.Second)
	if err := refresh(w, admin, false); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
}

// The person's look (light themes design 2026-11-29)

func TestThemeChangeInTheHubIsSeenAtOnce(t *testing.T) {
	// A person picks another look in the hub and comes back: the login is asked anew, but the people kept here are
	// younger than their refresh interval. Their stored theme must not win
	w := apitest.New(t)
	w.Login(w.Admin)
	if got := theme(w, me(w, w.Admin)); got != "aurora" {
		t.Fatalf("theme = %v", got)
	}
	w.Hub.Edit(admin, func(p *hub.Person) { p.Theme = "pastel" })
	w.Client.Forget(nil)
	if got := theme(w, me(w, w.Admin)); got != "pastel" {
		t.Fatalf("theme = %v", got)
	}
}

func TestALookThatDiffersDuringAnOutageKeepsThePersonIn(t *testing.T) {
	// The kept login (or its grace answer while the hub is down) can carry an older theme than the people kept here:
	// during an outage that must not turn into "hub can't be reached"
	w := apitest.New(t)
	w.Login(w.Admin)
	setThemeHere(t, w, admin, "pastel")
	w.Hub.Down(true)
	if got := theme(w, me(w, w.Admin)); got != "pastel" {
		t.Fatalf("theme = %v", got)
	}
}

func TestALookTheKeptLoginLagsBehindIsRefreshedOnce(t *testing.T) {
	// The people kept here already have the new theme, the login the client keeps (up to a minute, or its grace answer
	// during an outage) still the old one: one forced refresh can't settle that, so it isn't repeated on every request
	w := apitest.New(t)
	w.Login(w.Admin)
	w.Hub.Edit(admin, func(p *hub.Person) { p.Theme = "pastel" })
	setThemeHere(t, w, admin, "pastel")
	calls := 0
	w.Client.Transport = func(path string, h map[string]string) (int, []byte, error) {
		if strings.HasSuffix(path, "/people") {
			calls++
		}
		return w.Hub.Transport(path, h)
	}
	for range 3 {
		w.WantStatus(me(w, w.Admin), 200)
	}
	if calls > 1 {
		t.Fatalf("the people were fetched %d times", calls)
	}
}

func TestALookSetBackIsSeenAtOnce(t *testing.T) {
	// A parent changes the look A to B in the hub: the login the person keeps still says A, one refresh is forced.
	// When they pick A again themselves, that must be forced anew, not mistaken for the old A
	w := apitest.New(t)
	w.Login(w.Admin)
	if got := theme(w, me(w, w.Admin)); got != "aurora" {
		t.Fatalf("theme = %v", got)
	}
	w.Hub.Edit(admin, func(p *hub.Person) { p.Theme = "pastel" })
	setThemeHere(t, w, admin, "pastel")
	w.WantStatus(me(w, w.Admin), 200) // kept login lags: forced once
	w.Client.Forget(nil)
	if got := theme(w, me(w, w.Admin)); got != "pastel" { // login and people agree
		t.Fatalf("theme = %v", got)
	}
	w.Hub.Edit(admin, func(p *hub.Person) { p.Theme = "aurora" })
	w.Client.Forget(nil)
	if got := theme(w, me(w, w.Admin)); got != "aurora" {
		t.Fatalf("theme = %v", got)
	}
}

func TestASkippedForcedRefreshIsTriedAgain(t *testing.T) {
	// Another refresh was running and may have fetched the people from before the change: the skipped, forced one must
	// not count as done. (Here another refresh really runs, with the people from before the change.)
	w := apitest.New(t)
	w.Login(w.Admin)
	if got := theme(w, me(w, w.Admin)); got != "aurora" {
		t.Fatalf("theme = %v", got)
	}
	entered, release := holdPeople(w)
	other := make(chan error)
	go func() { other <- refresh(w, admin, true) }()
	<-entered
	w.Hub.Edit(admin, func(p *hub.Person) { p.Theme = "pastel" })
	w.Client.Forget(nil)
	time.AfterFunc(200*time.Millisecond, release)
	w.WantStatus(me(w, w.Admin), 200)
	if err := <-other; err != nil {
		t.Fatal(err)
	}
	if got := theme(w, me(w, w.Admin)); got != "pastel" {
		t.Fatalf("theme = %v", got)
	}
}

func TestTwoLoginsOfOnePersonDontTakeTurns(t *testing.T) {
	// Phone and tablet: the phone's login says the look the people kept here have, the tablet's kept login an older
	// one. The phone's requests must not make the tablet's force a hub call again each time, not even with the hub down
	w := apitest.New(t)
	if got := theme(w, me(w, w.Admin)); got != "aurora" {
		t.Fatalf("theme = %v", got)
	}
	w.Hub.Edit(admin, func(p *hub.Person) { p.Theme = "pastel" })
	setThemeHere(t, w, admin, "pastel")
	w.Client.Forget(nil)
	// The tablet's login is Admin's, and its session still carries the old look
	calls := 0
	w.Client.Transport = func(path string, h map[string]string) (int, []byte, error) {
		tablet := h["Authorization"] == "Bearer tablet-tok"
		if tablet {
			h = w.Admin.Headers()
			h = map[string]string{"Authorization": h["Authorization"]}
			if strings.HasSuffix(path, "/people") {
				calls++
			}
		}
		status, body, err := w.Hub.Transport(path, h)
		if tablet && err == nil && strings.HasPrefix(path, "/api/session") {
			body = []byte(strings.Replace(string(body), `"theme":"pastel"`, `"theme":"aurora"`, 1))
		}
		return status, body, err
	}
	phone, tablet := w.Send, apitest.Bearer("tablet-tok")
	for range 6 {
		w.WantStatus(phone("GET", "/api/me", nil, w.Admin.Headers()), 200)
		w.WantStatus(phone("GET", "/api/me", nil, tablet), 200)
	}
	if calls > 1 {
		t.Fatalf("the tablet's login fetched the people %d times", calls)
	}
	w.Auth.Forget()
	calls = 0
	w.Hub.Down(true)
	for range 6 {
		w.WantStatus(phone("GET", "/api/me", nil, w.Admin.Headers()), 200)
		w.WantStatus(phone("GET", "/api/me", nil, tablet), 200)
	}
	if calls > 1 {
		t.Fatalf("the tablet's login asked for the people %d times with the hub down", calls)
	}
}

// A client that hangs up while the hub is slow must not abort the forced refresh (a 500, and rows half written): it
// runs on to its end, on a context the hangup doesn't cancel.
func TestARefreshSurvivesTheClientHangingUp(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Lena", "CHILD")
	ctx, hangUp := context.WithCancel(context.Background())
	w.Client.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if strings.HasSuffix(path, "/people") {
			hangUp() // the client is gone while the hub is still answering
		}
		return w.Hub.Transport(path, headers)
	}
	if _, err := w.People.Refresh(ctx, login(admin), true); err != nil {
		t.Fatalf("err = %v", err)
	}
	var n int
	if err := w.DB.QueryRow("SELECT count(*) FROM users WHERE name = 'Lena' AND is_active").Scan(&n); err != nil || n != 1 {
		t.Fatalf("Lena's rows: %d, %v", n, err)
	}
}
