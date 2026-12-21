package bring_test

// The Bring! client against a stubbed network (tests/test_bring.py). Nothing here reaches the real service.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/bring"
)

// network records each request and answers from a queue: a body, a status with a body, or an error.
type network struct {
	calls   []*http.Request
	bodies  []string
	answers []any
}

type status struct {
	code int
	body string
}

type cutOff struct{}

func (cutOff) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func (n *network) RoundTrip(r *http.Request) (*http.Response, error) {
	n.calls = append(n.calls, r)
	body := ""
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
	}
	n.bodies = append(n.bodies, body)
	answer := n.answers[0]
	n.answers = n.answers[1:]
	switch a := answer.(type) {
	case error:
		return nil, a
	case status:
		return &http.Response{StatusCode: a.code, Body: io.NopCloser(strings.NewReader(a.body)), Header: http.Header{}}, nil
	case cutOff:
		return &http.Response{StatusCode: 200, Body: io.NopCloser(a), Header: http.Header{}}, nil
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(answer.(string))), Header: http.Header{}}, nil
}

func stubbed(answers ...any) (*bring.HTTP, *network) {
	n := &network{answers: answers}
	return &bring.HTTP{Client: &http.Client{Transport: n}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, n
}

const auth = `{"uuid": "u-1", "publicUuid": "p-1", "access_token": "tok", "token_type": "Bearer", "refresh_token": "ref", "expires_in": 604800}`

func httpError(code int) status { return status{code, "{}"} }

func wantFailed(t *testing.T, err error, code string) *bring.Failed {
	t.Helper()
	f, ok := bring.AsFailed(err)
	if !ok || f.Code != code {
		t.Fatalf("err = %v, want a failure %q", err, code)
	}
	return f
}

func TestLoginSendsFormAndReadsUuid(t *testing.T) {
	client, n := stubbed(auth)
	session, err := client.Login(context.Background(), "a@b.ch", "geheim")
	if err != nil {
		t.Fatal(err)
	}
	if session.UUID != "u-1" || session.Token != "Bearer tok" {
		t.Fatalf("session = %+v", session)
	}
	request := n.calls[0]
	if request.URL.String() != "https://api.getbring.com/rest/v2/bringauth" || request.Method != "POST" {
		t.Fatalf("request = %s %s", request.Method, request.URL)
	}
	form, _ := url.ParseQuery(n.bodies[0])
	if len(form) != 2 || form.Get("email") != "a@b.ch" || form.Get("password") != "geheim" {
		t.Fatalf("form = %v", form)
	}
	if request.Header.Get("X-Bring-Api-Key") != bring.APIKey {
		t.Fatalf("key = %q", request.Header.Get("X-Bring-Api-Key"))
	}
}

func TestLoginRefusedIsLoginFailed(t *testing.T) {
	for _, code := range []int{400, 401} {
		client, _ := stubbed(httpError(code))
		_, err := client.Login(context.Background(), "a@b.ch", "falsch")
		wantFailed(t, err, "bring_login_failed")
	}
}

func TestLists(t *testing.T) {
	client, n := stubbed(auth, `{"lists": [{"listUuid": "l-1", "name": "Zuhause", "theme": "x"}]}`)
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	lists, err := client.Lists(context.Background(), session)
	if err != nil || len(lists) != 1 || lists[0] != (bring.List{UUID: "l-1", Name: "Zuhause"}) {
		t.Fatalf("lists = %v, %v", lists, err)
	}
	request := n.calls[1]
	if request.URL.String() != "https://api.getbring.com/rest/bringusers/u-1/lists" ||
		request.Header.Get("Authorization") != "Bearer tok" || request.Header.Get("X-Bring-User-Uuid") != "u-1" {
		t.Fatalf("request = %s %v", request.URL, request.Header)
	}
}

func TestAddSendsChanges(t *testing.T) {
	client, n := stubbed(auth, "")
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	err := client.Add(context.Background(), session, "l-1", []bring.Item{{Name: "Hörnli", Spec: "500 g"}, {Name: "WC-Papier"}})
	if err != nil {
		t.Fatal(err)
	}
	request := n.calls[1]
	if request.URL.String() != "https://api.getbring.com/rest/v2/bringlists/l-1/items" || request.Method != "PUT" {
		t.Fatalf("request = %s %s", request.Method, request.URL)
	}
	var body struct {
		Sender  string
		Changes []map[string]any
	}
	decode(t, n.bodies[1], &body)
	if body.Sender != "" || len(body.Changes) != 2 {
		t.Fatalf("body = %s", n.bodies[1])
	}
	for i, want := range [][3]string{{"Hörnli", "500 g", "TO_PURCHASE"}, {"WC-Papier", "", "TO_PURCHASE"}} {
		c := body.Changes[i]
		if c["itemId"] != want[0] || c["spec"] != want[1] || c["operation"] != want[2] {
			t.Fatalf("change %d = %v", i, c)
		}
		// No item uuid: Bring! then updates the item of that name instead of adding a second one (bring-api update_item)
		if _, has := c["uuid"]; has {
			t.Fatalf("change %d has a uuid: %v", i, c)
		}
	}
}

func TestFailuresAreBringFailed(t *testing.T) {
	for name, answer := range map[string]any{"unreachable": errors.New("down"), "timeout": context.DeadlineExceeded, "garbage": "kein json"} {
		client, _ := stubbed(answer)
		_, err := client.Login(context.Background(), "a@b.ch", "geheim")
		if f := wantFailed(t, err, "bring_failed"); f.Status != 0 {
			t.Errorf("%s: status %d", name, f.Status)
		}
	}
}

func TestServerErrorAfterLoginIsBringFailed(t *testing.T) {
	client, _ := stubbed(auth, httpError(500))
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	err := client.Add(context.Background(), session, "l-1", []bring.Item{{Name: "Milch"}})
	wantFailed(t, err, "bring_failed")
}

func TestFakeUsedWhenAsked(t *testing.T) {
	if _, ok := bring.NewClient(true).(*bring.Fake); !ok {
		t.Errorf("BRING_FAKE=1: not the fake")
	}
	if _, ok := bring.NewClient(false).(*bring.HTTP); !ok {
		t.Errorf("no BRING_FAKE: not the real one")
	}
}

func TestCutOffAnswerIsBringFailed(t *testing.T) {
	client, _ := stubbed(cutOff{})
	_, err := client.Login(context.Background(), "a@b.ch", "geheim")
	wantFailed(t, err, "bring_failed")
}

func TestListGoneIsItsOwnFailure(t *testing.T) {
	client, _ := stubbed(auth, httpError(404))
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	err := client.Add(context.Background(), session, "l-weg", []bring.Item{{Name: "Milch"}})
	wantFailed(t, err, "bring_list_gone")
}

func TestLoginKeepsTheRefreshTokenAndWhenItEnds(t *testing.T) {
	client, _ := stubbed(auth)
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	want := float64(time.Now().Unix()) + 604800
	if session.RefreshToken != "ref" || math.Abs(session.ExpiresAt-want) >= 5 {
		t.Fatalf("session = %+v", session)
	}
}

func TestRefreshAsksForANewToken(t *testing.T) {
	client, n := stubbed(`{"access_token": "new", "token_type": "Bearer", "expires_in": 3600}`)
	old := bring.Session{UUID: "u-1", PublicUUID: "p-1", Token: "Bearer tok", RefreshToken: "ref"}
	session, err := client.Refresh(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	if session.UUID != "u-1" || session.Token != "Bearer new" || session.RefreshToken != "ref" {
		t.Fatalf("session = %+v", session)
	}
	request := n.calls[0]
	if request.URL.String() != "https://api.getbring.com/rest/v2/bringauth/token" || request.Method != "POST" {
		t.Fatalf("request = %s %s", request.Method, request.URL)
	}
	// As the Bring! apps (bring-api) renew: with the session's headers
	if request.Header.Get("Authorization") != "Bearer tok" || request.Header.Get("X-Bring-User-Uuid") != "u-1" {
		t.Fatalf("headers = %v", request.Header)
	}
	form, _ := url.ParseQuery(n.bodies[0])
	if len(form) != 2 || form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "ref" {
		t.Fatalf("form = %v", form)
	}
}

func TestRefreshRefusedIsLoginExpired(t *testing.T) {
	for _, code := range []int{400, 401} {
		client, _ := stubbed(httpError(code))
		_, err := client.Refresh(context.Background(), bring.Session{UUID: "u-1", PublicUUID: "p-1", Token: "Bearer tok", RefreshToken: "ref"})
		wantFailed(t, err, "bring_login_expired")
	}
}

// The password is only ever in the login's form: it is in no error text and no log line.
func TestThePasswordIsInNoErrorAndNoLog(t *testing.T) {
	var logged bytes.Buffer
	n := &network{answers: []any{errors.New("down"), httpError(401)}}
	client := &bring.HTTP{Client: &http.Client{Transport: n}, Log: slog.New(slog.NewTextHandler(&logged, nil))}
	for range 2 {
		_, err := client.Login(context.Background(), "a@b.ch", "geheim-passwort")
		if err == nil || strings.Contains(err.Error(), "geheim") {
			t.Fatalf("err = %v", err)
		}
	}
	if strings.Contains(logged.String(), "geheim") {
		t.Fatalf("log = %s", logged.String())
	}
}

// A redirect is not followed: the body (the password, the refresh token) is not sent again, maybe to another host.
func TestARedirectIsNotFollowed(t *testing.T) {
	var reached bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	resp, err := bring.DefaultClient().Post(first.URL, "application/x-www-form-urlencoded", strings.NewReader("password=geheim"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if reached || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("reached = %v, status %d", reached, resp.StatusCode)
	}
}

// A redirect answer is a failure, not an empty success.
func TestARedirectAnswerIsBringFailed(t *testing.T) {
	client, _ := stubbed(auth, status{307, ""})
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	wantFailed(t, client.Add(context.Background(), session, "l-1", []bring.Item{{Name: "Milch"}}), "bring_failed")
}

// What is logged and answered about a failed call has no URL: it holds the user's and the list's uuid.
func TestNoUrlInLogOrError(t *testing.T) {
	var logged bytes.Buffer
	failure := &url.Error{Op: "Get", URL: "https://api.getbring.com/rest/bringusers/u-1/lists", Err: errors.New("connection refused")}
	n := &network{answers: []any{auth, failure}}
	client := &bring.HTTP{Client: &http.Client{Transport: n}, Log: slog.New(slog.NewTextHandler(&logged, nil))}
	session, _ := client.Login(context.Background(), "a@b.ch", "geheim")
	_, err := client.Lists(context.Background(), session)
	if err == nil || strings.Contains(err.Error(), "u-1") || strings.Contains(logged.String(), "u-1") || !strings.Contains(logged.String(), "connection refused") {
		t.Fatalf("err = %v, log = %s", err, logged.String())
	}
}
