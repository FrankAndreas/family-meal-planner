package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
)

func request(headers ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return r
}

func TestRequestLogin(t *testing.T) {
	for name, c := range map[string]struct {
		r          *http.Request
		token      string
		outsideIP  string
		needHeader bool
		none       bool
	}{
		"nothing":          {r: request(), none: true},
		"bearer":           {r: request("Authorization", "Bearer abc"), token: "abc"},
		"scheme any case":  {r: request("Authorization", "bEaReR  abc "), token: "abc"},
		"another scheme":   {r: request("Authorization", "Basic abc"), none: true},
		"empty bearer":     {r: request("Authorization", "Bearer  "), none: true},
		"cookie":           {r: request("Cookie", "hub_session=xyz"), token: "xyz", needHeader: true},
		"last cookie wins": {r: request("Cookie", "hub_session=old; hub_session=new"), token: "new", needHeader: true},
		"bearer beats it":  {r: request("Authorization", "Bearer abc", "Cookie", "hub_session=xyz"), token: "abc"},
		"outside nothing":  {r: request("Cf-Connecting-Ip", "203.0.113.7"), none: true, needHeader: true},
		"outside hub":      {r: request("Cf-Connecting-Ip", "203.0.113.7", "Authorization", "Bearer abc"), none: true, needHeader: true},
		"outside cf":       {r: request("Cf-Connecting-Ip", "203.0.113.7", "Cf-Access-Jwt-Assertion", "cf-x"), token: "cf-x", outsideIP: "203.0.113.7", needHeader: true},
		"outside empty ip": {r: request("Cf-Connecting-Ip", "", "Cf-Access-Jwt-Assertion", "cf-x"), token: "cf-x", outsideIP: "", needHeader: true},
	} {
		t.Run(name, func(t *testing.T) {
			login, needs := auth.RequestLogin(c.r)
			if needs != c.needHeader {
				t.Errorf("needs the header = %v, want %v", needs, c.needHeader)
			}
			if c.none {
				if login != nil {
					t.Errorf("login = %+v, want none", login)
				}
				return
			}
			if login == nil || login.Token != c.token || (login.OutsideIP != nil) != (c.outsideIP != "" || c.r.Header.Get("Cf-Connecting-Ip") != "" || name == "outside empty ip") {
				t.Fatalf("login = %+v", login)
			}
			if login.OutsideIP != nil && *login.OutsideIP != c.outsideIP {
				t.Errorf("outside ip = %q, want %q", *login.OutsideIP, c.outsideIP)
			}
		})
	}
}
