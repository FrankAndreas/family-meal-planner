// Package apitest is the world every API test runs in: a fresh database with the parent Admin (a row from before the
// hub, not yet linked to it), a fake family hub with Admin, a clock, and requests straight into the handler.
//
// Later parts add their fakes (AI, Bring, the resolver) to the World.
package apitest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"
	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/api"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/bring"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/importer"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/people"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/swissmilk"
)

// Admin is the parent every test starts with.
const Admin = "Admin"

// The test routes: only the test handler has them (see testRoutes).
const (
	// RefuseRoute is a POST route behind the login that always refuses with 409 {"detail": {"code": "refused",
	// "n": 3}}, for what the login adds to an answer that is an error.
	RefuseRoute = "/api/_test/refuse"
)

// Headers are request headers.
type Headers map[string]string

// With is a copy of h with more headers added (later ones win).
func (h Headers) With(more ...Headers) Headers {
	out := Headers{}
	for _, part := range append([]Headers{h}, more...) {
		for k, v := range part {
			out[k] = v
		}
	}
	return out
}

var (
	// CSRF is what a change made with the hub's cookie must carry (auth.CSRFValue).
	CSRF = Headers{auth.CSRFHeader: auth.CSRFValue}
	// OutsideIP marks a request as coming through the Cloudflare tunnel (helpers.OUTSIDE).
	OutsideIP = Headers{auth.TunnelHeader: "203.0.113.7"}
)

// Bearer logs in with a hub token as Authorization: Bearer.
func Bearer(token string) Headers { return Headers{"Authorization": "Bearer " + token} }

// Cookie logs in with the person's hub_session cookie, as the browser does at home; csrf adds the header a change
// needs.
func Cookie(name string, csrf bool) Headers {
	h := Headers{"Cookie": auth.CookieName + "=" + fakehub.Token(name)}
	if csrf {
		return h.With(CSRF)
	}
	return h
}

// OutsideHeaders is a request through the Cloudflare tunnel, logged in with Cloudflare Access's token for name.
func OutsideHeaders(name string, extra ...Headers) Headers {
	return OutsideIP.With(append([]Headers{{auth.CloudflareHeader: fakehub.CloudflareToken(name)}}, extra...)...)
}

// Person is someone in the family: how a test asks as them.
type Person struct {
	Name string
	Role string
	// ID is the person's row in the planner (0 until their first request: Parent and Child make it).
	ID int64
	// outside: asks through the Cloudflare tunnel, with Cloudflare Access's login
	outside bool
}

// Headers are the request headers that log the person in: their hub token as a Bearer; outside, Cloudflare's, with the
// header a change needs (a page sends it on every change).
func (p *Person) Headers() Headers {
	if p.outside {
		return OutsideHeaders(p.Name, CSRF)
	}
	return Bearer(fakehub.Token(p.Name))
}

// Clock is the app's clock (api.Deps.Now): the real one until a test sets it.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// Set fixes the clock at `at` (naive UTC, as the database holds it); call it again to move it.
func (c *Clock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// Advance moves a fixed clock on.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Now is the moment Set fixed, or the real time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.IsZero() {
		return time.Now().UTC()
	}
	return c.now
}

// World is one test's app: its database, hub client, fake hub, login and people, and the handler.
type World struct {
	t  *testing.T
	DB *sql.DB
	// DataDir is the folder of the app's files (DATA_DIR), empty at first.
	DataDir  string
	Settings config.Settings
	Client   *hub.Client
	Hub      *fakehub.Hub
	Auth     *auth.Auth
	People   *people.People
	Clock    *Clock
	// Internet is the fake internet behind the real fetcher (nil without WithRealFetcher)
	Internet *fetchtest.Net
	// Bring is the fake Bring! the shopping list sends to (BRING_FAKE=1 of the tests): it records what was sent; no test
	// reaches the real service
	Bring *bring.Fake
	// Importer runs the imports of the inbox: Wait for them before looking at an item
	Importer *importer.Importer
	// Web is where the photo links go (api.Deps.PhotoFetcher): a fake web, or with WithRealFetcher the real fetcher on a
	// fake internet
	Web Pages
	// Admin is the parent every test starts with: in the hub, and in the planner as a row not linked to the hub yet
	// (the first request links it).
	Admin   *Person
	Handler http.Handler
}

// Option changes how New sets the world up.
type Option func(*api.Deps)

// WithRealFetcher makes the app fetch links with the real fetcher (api.LinkPhotos), over a fake internet: names and pages
// are put on w.Web, and w.Internet has the fake DNS and the requests the web received.
func WithRealFetcher() Option {
	return func(d *api.Deps) { d.PhotoFetcher = realFetcher{} }
}

// WithOpenListHook is api.Deps.AfterOpenList: the test sees what the start of a shopping list found, and may change it
// (test_two_parents_start_at_once: none, where one is open).
func WithOpenListHook(hook func(q.ShoppingList, bool) (q.ShoppingList, bool)) Option {
	return func(d *api.Deps) { d.AfterOpenList = hook }
}

// realFetcher asks New for the real fetcher.
type realFetcher struct{}

func (realFetcher) PhotoFromLink(context.Context, string) ([]byte, error) { panic("replaced by New") }

// forbiddenAI is the AI of a test that gave none (WithAI): a call fails the test, so none can reach the live service.
type forbiddenAI struct{ t *testing.T }

func (f forbiddenAI) fail() error {
	f.t.Errorf("the AI was called, but the test gave it none (apitest.WithAI)")
	return ai.ErrFailed
}

func (f forbiddenAI) Read(context.Context, string, [][]byte) (ai.ReadResult, error) {
	return ai.ReadResult{}, f.fail()
}

func (f forbiddenAI) Translate(context.Context, ai.Text, string) (ai.Translation, error) {
	return ai.Translation{}, f.fail()
}

func (f forbiddenAI) Categorize(context.Context, []ai.Recipe) (ai.Categories, error) {
	return ai.Categories{}, f.fail()
}

// WithAI sets the AI the app asks (api.Deps.AI): a fake of the test's own. The settings still say whether the AI is on
// (WithAIOn).
func WithAI(client ai.Client) Option {
	return func(d *api.Deps) { d.AI = client }
}

// WithAIOn switches the AI on as the environment does (a token and a product ID; AI_CALLS_PER_HOUR is the default
// unless calls is more than zero): the tests never reach the real service.
func WithAIOn(calls int) Option {
	return WithSettings(func(s *config.Settings) {
		s.AIToken, s.AIProductID = "tok-secret", "prod-4711"
		if calls != 0 {
			s.AICallsPerHour = calls
		}
	})
}

// WithSettings changes the settings the app starts with (the environment's, read once at the start).
func WithSettings(change func(*config.Settings)) Option {
	return func(d *api.Deps) { change(&d.Settings) }
}

// New is the setup every test starts with: an empty database (the schema of 0013, the settings row), a data folder of
// its own, and a fake hub with the parent Admin, whose row in the planner is from before the hub. The default language
// is German. Requests are made on the test's goroutine, and the people refresh runs inside them.
func New(t *testing.T, options ...Option) *World {
	t.Helper()
	// The pictures' library, once per process
	if err := pictures.Start(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := api.NewHubClient()
	a := auth.New(conn, client, quiet)
	clock := &Clock{}
	a.People.Now = clock.Now
	zone, err := time.LoadLocation(config.DefaultTZ)
	if err != nil {
		t.Fatal(err)
	}
	web := &Web{pages: map[string]Page{}}
	w := &World{
		Web: web, t: t, DB: conn, DataDir: dir, Client: client, Auth: a, People: a.People, Clock: clock,
		Settings: config.Settings{DatabaseURL: "sqlite:///" + filepath.Join(dir, "test.db"), DataDir: dir, DefaultLanguage: "de", Location: zone,
			AIModel: config.DefaultAIModel, AICallsPerHour: config.DefaultAICallsPerHour},
	}
	w.Bring = bring.NewFake()
	w.Hub = fakehub.New(client, a.People.Forget)
	w.Hub.Add(Admin, "PARENT")
	w.Admin = &Person{Name: Admin, Role: "PARENT"}
	// Every test starts like an installation from before the family hub: the parent "Admin", not yet linked to the
	// hub, which happens at the first login
	w.Exec(`INSERT INTO users (name, name_key, role, is_active, created_at) VALUES (?, ?, 'PARENT', 1, ?)`,
		Admin, pytext.Casefold(Admin), clock.Now().UTC().Format("2006-01-02 15:04:05.000000"))
	w.Admin.ID = 1

	deps := api.Deps{DB: conn, Settings: w.Settings, Hub: client, Auth: a, Now: clock.Now, PhotoFetcher: web, AI: forbiddenAI{t}, Bring: w.Bring}
	for _, option := range options {
		option(&deps)
	}
	// Every world has a fake internet behind the fetcher the imports use: no test reaches the real one
	w.Internet = fetchtest.New()
	fetcher := w.Internet.Fetcher()
	if _, ok := deps.PhotoFetcher.(realFetcher); ok {
		w.Web = NetWeb{w.Internet}
		deps.PhotoFetcher = api.LinkPhotos{Fetcher: fetcher}
	}
	deps.Fetcher = fetcher
	deps.Swissmilk = swissmilk.New(fetcher)
	deps.Importer = &importer.Importer{
		DB: conn, Settings: deps.Settings, AI: deps.AI, Fetcher: fetcher, Swissmilk: deps.Swissmilk, Now: clock.Now, Log: quiet,
	}
	w.Importer = deps.Importer
	w.Settings = deps.Settings
	mux := http.NewServeMux()
	mux.Handle("/api/_test/", testRoutes(a))
	mux.Handle("/", api.New(deps))
	w.Handler = mux

	t.Cleanup(func() {
		w.Importer.Wait()
		client.Forget(nil)
		a.People.Forget()
		// Hub ids start at 1 in every test: no forced-refresh memory from the last one
		a.Forget()
		conn.Close()
	})
	return w
}

func testRoutes(a *auth.Auth) http.Handler {
	mux := http.NewServeMux()
	config := huma.DefaultConfig("test", "0")
	config.CreateHooks = nil
	h := humago.New(mux, config)
	loggedIn := huma.Middlewares{a.LoggedIn(h)}
	huma.Register(h, huma.Operation{
		OperationID: "test-refuse", Method: http.MethodPost, Path: RefuseRoute, Middlewares: loggedIn,
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body map[string]bool }, error) {
		return nil, apierr.New(http.StatusConflict, "refused", map[string]any{"n": 3})
	})
	return mux
}

// Exec runs a statement on the world's database.
func (w *World) Exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.DB.Exec(query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// Parent adds a parent to the hub (with access to the planner) and logs them in: their row in the planner exists
// afterwards (helpers.create_user with role PARENT).
func (w *World) Parent(name string) *Person { return w.add(name, "PARENT") }

// Child adds a child to the hub (with access to the planner) and logs them in (helpers.create_user).
func (w *World) Child(name string) *Person { return w.add(name, "CHILD") }

func (w *World) add(name, role string) *Person {
	w.t.Helper()
	w.Hub.Add(name, role)
	p := &Person{Name: name, Role: role}
	w.Login(p)
	return p
}

// Login makes the person's first request, so their row in the planner exists, and notes its id (helpers.login).
func (w *World) Login(p *Person) *Person {
	w.t.Helper()
	r := w.Do(http.MethodGet, "/api/me", nil, p)
	if r.StatusCode != http.StatusOK {
		w.t.Fatalf("login of %s: %d %s", p.Name, r.StatusCode, w.Body(r))
	}
	var me struct{ ID int64 }
	w.Decode(r, &me)
	p.ID = me.ID
	return p
}

// Outside is the person asking through the Cloudflare tunnel with Cloudflare Access's login, as the page does.
func (w *World) Outside(p *Person) *Person {
	out := *p
	out.outside = true
	return &out
}

// RemoveFromHub: the hub no longer lists the person for the planner; their data stays here, hidden
// (helpers.remove_from_hub).
func (w *World) RemoveFromHub(p *Person) { w.Hub.RemoveAccess(p.Name) }

// ConfirmEmail: the person confirmed `address` in the hub, which shares the addresses with the planner. Taken over at
// the next sync of the people: now (helpers.confirm_email).
func (w *World) ConfirmEmail(p *Person, address string) {
	w.t.Helper()
	w.Hub.ShareEmails(true)
	w.Hub.Edit(p.Name, func(person *hub.Person) { person.Email = address })
	w.Client.Forget(nil)
	w.People.Forget()
	w.Login(p)
}

// Do sends a request to the handler as `as` (nil: nobody); body (unless nil) goes as JSON.
func (w *World) Do(method, path string, body any, as *Person) *http.Response {
	w.t.Helper()
	var headers Headers
	if as != nil {
		headers = as.Headers()
	}
	return w.Send(method, path, body, headers)
}

// Send sends a request with exactly these headers; body (unless nil) goes as JSON.
func (w *World) Send(method, path string, body any, headers ...Headers) *http.Response {
	w.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			w.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	return w.Serve(newRequest(method, path, reader, headers))
}

// SendRaw sends a request whose body is the text as it is (not JSON).
func (w *World) SendRaw(method, path, body string, headers ...Headers) *http.Response {
	w.t.Helper()
	return w.Serve(newRequest(method, path, bytes.NewReader([]byte(body)), headers))
}

func newRequest(method, path string, body io.Reader, headers []Headers) *http.Request {
	req := httptest.NewRequest(method, path, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, h := range headers {
		for k, v := range h {
			req.Header.Set(k, v)
		}
	}
	return req
}

// Serve is the handler's answer to the request. It never ends the test, so it may run in a goroutine.
func (w *World) Serve(req *http.Request) *http.Response {
	rec := httptest.NewRecorder()
	w.Handler.ServeHTTP(rec, req)
	return rec.Result()
}

// Get is Do with GET and no body.
func (w *World) Get(path string, as *Person) *http.Response {
	w.t.Helper()
	return w.Do(http.MethodGet, path, nil, as)
}

// Body is the answer's body. It can be read again: the answer keeps it.
func (w *World) Body(r *http.Response) []byte {
	w.t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return raw
}

// Decode reads the JSON body into v.
func (w *World) Decode(r *http.Response, v any) {
	w.t.Helper()
	raw := w.Body(r)
	if err := json.Unmarshal(raw, v); err != nil {
		w.t.Fatalf("answer %d is not the JSON expected (%v): %s", r.StatusCode, err, raw)
	}
}

// JSON is the body as a JSON object.
func (w *World) JSON(r *http.Response) map[string]any {
	w.t.Helper()
	var m map[string]any
	w.Decode(r, &m)
	return m
}

// List is the body as a JSON list of objects.
func (w *World) List(r *http.Response) []map[string]any {
	w.t.Helper()
	var l []map[string]any
	w.Decode(r, &l)
	return l
}

// Detail is the body's "detail" (an error's code, or the code with its values).
func (w *World) Detail(r *http.Response) any { return w.JSON(r)["detail"] }

// WantStatus fails the test unless the answer has the status.
func (w *World) WantStatus(r *http.Response, status int) {
	w.t.Helper()
	if r.StatusCode != status {
		w.t.Fatalf("got %d %s, want %d", r.StatusCode, w.Body(r), status)
	}
}

// WantError fails the test unless the answer has the status and the error code.
func (w *World) WantError(r *http.Response, status int, code string) {
	w.t.Helper()
	if r.StatusCode != status || w.Detail(r) != code {
		w.t.Fatalf("got %d %s, want %d %q", r.StatusCode, w.Body(r), status, code)
	}
}

// SendFile posts a form with one file (the field "file") to the path, with exactly these headers.
func (w *World) SendFile(path string, name, contentType string, data []byte, headers ...Headers) *http.Response {
	w.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`},
		"Content-Type":        {contentType},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	part.Write(data)
	form.Close()
	return w.Serve(newRequest(http.MethodPost, path, &body, append([]Headers{{"Content-Type": form.FormDataContentType()}}, headers...)))
}
