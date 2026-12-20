package api_test

// From outside (through the Cloudflare tunnel) the Cloudflare Access login counts, passed on to the family hub
// (2026-10-30): tests/test_outside_login.py. Invented people.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

func TestCloudflareLoginFromOutside(t *testing.T) {
	w := apitest.New(t)
	found := w.Get("/api/me", w.Outside(w.Admin))
	w.WantStatus(found, 200)
	if got := w.JSON(found)["name"]; got != admin {
		t.Fatalf("name = %v", got)
	}
}

func TestAHubLoginCountsForNothingOutside(t *testing.T) {
	// A hub token or cookie arriving through the tunnel can only be a stolen home login
	w := apitest.New(t)
	w.WantStatus(w.Send("GET", "/api/me", nil, apitest.OutsideIP.With(apitest.Bearer(fakehub.Token(admin)))), 401)
	w.WantStatus(w.Send("GET", "/api/me", nil, apitest.OutsideIP.With(apitest.Cookie(admin, false))), 401)
}

func TestChangesFromOutsideNeedTheHeader(t *testing.T) {
	w := apitest.New(t)
	body := fields{"title": "Rösti", "servings": 2, "ingredients": []any{}, "steps": []any{}, "tags": []any{}}
	w.WantError(w.Send("POST", "/api/recipes", body, apitest.OutsideHeaders(admin)), 403, "csrf")
	w.WantStatus(w.Send("POST", "/api/recipes", body, apitest.OutsideHeaders(admin, apitest.CSRF)), 201)
}

func TestUnknownToTheHubFromOutside(t *testing.T) {
	// Cloudflare let the address in, but the hub knows no one with it (not confirmed there)
	w := apitest.New(t)
	w.WantError(w.Send("GET", "/api/me", nil, apitest.OutsideHeaders("Nobody")), 403, "no_access")
}

func TestLogoutFromOutsideIsCloudflares(t *testing.T) {
	w := apitest.New(t)
	t.Setenv("HUB_PUBLIC_URL", "https://home.local.example.ch")
	if got := w.JSON(w.Send("GET", "/api/hub", nil, apitest.OutsideIP))["logout_url"]; got != "/cdn-cgi/access/logout" {
		t.Fatalf("outside logout_url = %v", got)
	}
	if got := w.JSON(w.Get("/api/hub", nil))["logout_url"]; got != "https://home.local.example.ch/logout" {
		t.Fatalf("home logout_url = %v", got)
	}
}

func TestOutsideWithoutCloudflaresLogin(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Send("GET", "/api/me", nil, apitest.OutsideIP), 401)
}

func TestAHubCookieBesideCloudflaresLoginCountsForNothing(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Mia", "CHILD")
	cookie := apitest.Cookie("Mia", false)
	if got := w.JSON(w.Send("GET", "/api/me", nil, apitest.OutsideHeaders(admin, cookie)))["name"]; got != admin {
		t.Fatalf("name = %v", got)
	}
	if got := w.JSON(w.Send("GET", "/api/me", nil, apitest.OutsideHeaders(admin, apitest.Bearer(fakehub.Token("Mia")))))["name"]; got != admin {
		t.Fatalf("name = %v", got)
	}
}

func TestACloudflareTokenAtHomeIsNoLogin(t *testing.T) {
	// Which login a request carries depends on where it came from, never on the token's text (security review
	// 2026-10-31): at home Cloudflare's token goes to the hub as a hub login, which it is not
	w := apitest.New(t)
	for _, text := range []string{fakehub.CloudflareToken(admin), "cf:" + fakehub.CloudflareToken(admin)} {
		w.WantStatus(w.Send("GET", "/api/me", nil, apitest.Bearer(text)), 401)
		w.WantStatus(w.Send("GET", "/api/me", nil, apitest.Headers{"Cookie": "hub_session=" + text}), 401)
	}
}

func TestTheFamilyListFromOutsideAsksTheHubWithCloudflaresLogin(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Mia", "CHILD")
	var asked []map[string]string
	w.Client.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if strings.HasSuffix(path, "/people") {
			asked = append(asked, headers)
		}
		return w.Hub.Transport(path, headers)
	}
	found := w.Send("GET", "/api/users", nil, apitest.OutsideHeaders(admin, apitest.Bearer(fakehub.Token("Mia"))))
	w.WantStatus(found, 200)
	if !contains(namesOf(w, found), "Mia") {
		t.Fatalf("people = %s", w.Body(found))
	}
	if len(asked) == 0 {
		t.Fatal("the hub wasn't asked for the people")
	}
	for _, h := range asked {
		if h["Cf-Access-Jwt-Assertion"] != fakehub.CloudflareToken(admin) || h["Cf-Connecting-Ip"] == "" {
			t.Errorf("the people were asked with %v", h)
		}
	}
}

func TestSomeoneUnknownOutsideGetsInOnceTheHubKnowsThem(t *testing.T) {
	// A "not logged in" from outside may be a hub without Cloudflare's keys or a just-confirmed address: not kept
	w := apitest.New(t)
	w.WantStatus(w.Send("GET", "/api/me", nil, apitest.OutsideHeaders("Mia")), 403)
	w.Hub.Add("Mia", "CHILD", fakehub.ID(99))
	w.WantStatus(w.Send("GET", "/api/me", nil, apitest.OutsideHeaders("Mia")), 200)
}

func TestChangesFromOutsideNeedTheHeaderForUploadsAndDeletesToo(t *testing.T) {
	w := apitest.New(t)
	body := fields{"title": "Rösti", "servings": 2, "ingredients": []any{}, "steps": []any{}, "tags": []any{}}
	made := w.JSON(w.Send("POST", "/api/recipes", body, apitest.OutsideHeaders(admin, apitest.CSRF)))
	upload := w.SendFile(idPath(made, "/photo"), "a.jpg", "image/jpeg", []byte("x"), apitest.OutsideHeaders(admin))
	w.WantError(upload, 403, "csrf")
	w.WantError(w.Send("DELETE", idPath(made, ""), nil, apitest.OutsideHeaders(admin)), 403, "csrf")
}

func namesOf(w *apitest.World, r *http.Response) []string {
	var found []string
	for _, u := range w.List(r) {
		found = append(found, u["name"].(string))
	}
	return found
}
