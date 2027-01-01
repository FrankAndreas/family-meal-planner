package api_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend/internal/apitest"
)

var paramRe = regexp.MustCompile(`\{[^}]+\}`)

// Every route of the API is behind the login (and a cookie login's change header) except the two the pages read before
// anyone is logged in, /api/config and /api/hub, the mail worker's /api/inbound (its secret, TestInboundSecret), the hub's /api/wall (its key, TestWallNeedsTheKeyAtHome) and the photos: <img> can't send the token (checked apart, below). The test goes through the routes the OpenAPI document lists, so a
// route that a later part registers without the login fails here, whatever it does: nothing is listed by hand.
func TestEveryApiRouteIsBehindTheLogin(t *testing.T) {
	w := apitest.New(t)
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	w.Decode(w.Send("GET", "/openapi.json", nil), &doc)

	checked := 0
	for path, operations := range doc.Paths {
		if !strings.HasPrefix(path, "/api/") || path == "/api/config" || path == "/api/hub" || path == "/api/photos/{name}" || path == "/api/inbound" || path == "/api/wall" {
			continue
		}
		for method := range operations {
			method = strings.ToUpper(method)
			url := paramRe.ReplaceAllString(path, "1")
			checked++
			if r := w.Do(method, url, nil, nil); r.StatusCode != http.StatusUnauthorized || w.Detail(r) != "not_logged_in" {
				t.Errorf("%s %s without a login: %d %s, want 401 not_logged_in", method, path, r.StatusCode, w.Body(r))
			}
			if method != http.MethodGet && method != http.MethodHead {
				r := w.Send(method, url, nil, apitest.Cookie(apitest.Admin, false))
				if r.StatusCode != http.StatusForbidden || w.Detail(r) != "csrf" {
					t.Errorf("%s %s with the cookie and no header: %d %s, want 403 csrf", method, path, r.StatusCode, w.Body(r))
				}
			}
		}
	}
	// The photos need no login (their names are random; from outside Cloudflare Access lets only the family through):
	// without one a missing photo is a 404, not a 401, and a change is not what they take
	if r := w.Do("GET", "/api/photos/"+strings.Repeat("0", 32)+".jpg", nil, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("a photo without a login: %d %s, want 404", r.StatusCode, w.Body(r))
	}
	// /api/me, /api/users, /api/users/removed, DELETE /api/users/{id}, GET and PATCH /api/settings
	if checked < 6 {
		t.Fatalf("only %d operations found in the document", checked)
	}
}
