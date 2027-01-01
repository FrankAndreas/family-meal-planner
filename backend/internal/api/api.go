// Package api builds the HTTP handler: the meal planner's routes, served with Huma on net/http.
package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/go/hub"
	_ "github.com/frankandreas/family-meal-planner/backend/internal/apierr" // its init makes Huma's own failures answer in the contract's shape

	"github.com/frankandreas/family-meal-planner/backend/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend/internal/bring"
	"github.com/frankandreas/family-meal-planner/backend/internal/config"
	"github.com/frankandreas/family-meal-planner/backend/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend/internal/importer"
	"github.com/frankandreas/family-meal-planner/backend/internal/swissmilk"
)

// Deps is what the handlers need. Its fields come with the parts that use them.
type Deps struct {
	DB       *sql.DB
	Settings config.Settings
	// Hub is the family hub as the planner sees it (nil: a client with the planner's app key, reading HUB_URL,
	// HUB_PUBLIC_URL and HUB_APP_KEY).
	Hub *hub.Client
	// Auth resolves the logins and owns the people refresh (nil: a new one for DB and Hub).
	Auth *auth.Auth
	// PhotoFetcher reads the picture a link shows (nil: every link fails; the fetch of a later part is wired in)
	PhotoFetcher PhotoFetcher
	// AI reads, translates and sorts recipes (nil: the fake with AI_FAKE=1, else Infomaniak's service, as the settings
	// say; whether the AI is on at all is the settings' too).
	AI ai.Client
	// Fetcher reads the pages links name (nil: the real one); Swissmilk is the one way to Swissmilk (nil: one that fetches
	// with Fetcher)
	Fetcher   *fetch.Fetcher
	Swissmilk *swissmilk.Client
	// Importer runs the imports of the inbox (nil: one for these deps)
	Importer *importer.Importer
	// Bring is the shopping list's way to Bring! (nil: the fake with BRING_FAKE=1, else the real service)
	Bring bring.Client
	// Now is the clock of the planner's rules (nil: the real one); tests fix it.
	Now func() time.Time
	// SwissmilkBudget is how long a Swissmilk search may take, recipe pages included (0: 15 s)
	SwissmilkBudget time.Duration
	// AfterOpenList is a test's look at what the start of a shopping list found as the open list (nil in the app): it may
	// answer another, as a second parent starting a list at the same moment would see none.
	AfterOpenList func(q.ShoppingList, bool) (q.ShoppingList, bool)
}

type server struct {
	Deps
	api huma.API
	// searches is when each person last searched Swissmilk
	searches searchLimit
	// sessionMu: one renewal of Bring!'s session at a time (_session_lock)
	sessionMu sync.Mutex
}

type healthOutput struct {
	// Any JSON in the document
	Body any
}

// NewHubClient is the planner's hub client: its app key at the hub is "meals" unless HUB_APP_KEY says otherwise.
func NewHubClient() *hub.Client { return &hub.Client{DefaultAppKey: "meals"} }

// loggedIn registers an operation behind the hub login (and the change header of a cookie login). Every /api route
// but /api/config, /api/hub, /api/inbound and /api/wall goes through it or parentOnly: login_routes_test.go fails for one that doesn't.
func loggedIn[I, O any](s *server, op huma.Operation, handler func(context.Context, *I) (*O, error)) {
	op.Middlewares = append(op.Middlewares, s.Auth.LoggedIn(s.api))
	huma.Register(s.api, op, handler)
}

// parentOnly registers an operation only parents may use: the login first, then the role, both before the body is
// read (require_parent).
func parentOnly[I, O any](s *server, op huma.Operation, handler func(context.Context, *I) (*O, error)) {
	op.Middlewares = append(op.Middlewares, s.Auth.LoggedIn(s.api), s.Auth.Parent(s.api))
	huma.Register(s.api, op, handler)
}

type requestKey struct{}

// request is the HTTP request of a handler's context (every operation has it, see New).
func request(ctx context.Context) *http.Request { return ctx.Value(requestKey{}).(*http.Request) }

// New returns the API handler. With CORS_ORIGINS set (Settings.CORSOrigins) the browser tests' frontend, on a port of
// its own, may call it; in Docker nginx serves both and it is unset.
func New(deps Deps) http.Handler {
	_, mux := newServer(deps)
	var handler http.Handler = unmatched(mux)
	if len(deps.Settings.CORSOrigins) > 0 {
		handler = cors(handler, deps.Settings.CORSOrigins)
	}
	return handler
}

// Document is the API's OpenAPI document, as JSON. scripts/compare-api-types.sh holds the frontend's types against it.
func Document() ([]byte, error) {
	s, _ := newServer(Deps{})
	return json.MarshalIndent(s.api.OpenAPI(), "", "  ")
}

func newServer(deps Deps) (*server, *http.ServeMux) {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Hub == nil {
		deps.Hub = NewHubClient()
	}
	if deps.AI == nil {
		deps.AI = ai.NewClient(deps.Settings)
	}
	if deps.Auth == nil {
		deps.Auth = auth.New(deps.DB, deps.Hub, nil)
		deps.Auth.People.Now = deps.Now
	}
	if deps.Bring == nil {
		deps.Bring = bring.NewClient(deps.Settings.BringFake)
	}
	if deps.Fetcher == nil {
		deps.Fetcher = &fetch.Fetcher{}
	}
	if deps.Swissmilk == nil {
		deps.Swissmilk = swissmilk.New(deps.Fetcher)
	}
	if deps.Importer == nil {
		deps.Importer = &importer.Importer{
			DB: deps.DB, Settings: deps.Settings, AI: deps.AI, Fetcher: deps.Fetcher, Swissmilk: deps.Swissmilk, Now: deps.Now,
		}
	}
	mux := http.NewServeMux()
	s := &server{Deps: deps, api: humago.New(mux, newConfig())}
	s.api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		r, _ := humago.Unwrap(ctx)
		next(huma.WithValue(ctx, requestKey{}, r))
	})
	s.api.UseMiddleware(s.onlyKnownKeys)

	huma.Register(s.api, huma.Operation{
		OperationID: "health",
		Method:      http.MethodGet,
		Path:        "/health",
	}, func(ctx context.Context, _ *struct{}) (*healthOutput, error) {
		return &healthOutput{Body: map[string]string{"status": "ok"}}, nil
	})
	s.registerUsers()
	s.registerSettings()
	// The fixed paths first, as Python's router has them before /api/recipes/{recipe_id}
	s.registerCategorize()
	s.registerRecipes()
	s.registerAI()
	s.registerInbox()
	s.registerPlan()
	s.registerWall()
	s.registerUseUp()
	s.registerSuggestions()
	s.registerSwissmilk()
	s.registerShopping()
	allowUnknownProperties(s.api.OpenAPI().Components.Schemas)
	documentSchemas(s.api.OpenAPI().Components.Schemas)
	return s, mux
}

// unmatched answers a path no route has as FastAPI does: 404 {"detail": "Not Found"}, and a path with other methods
// only 405 {"detail": "Method Not Allowed"} with the methods in Allow. ServeMux's own answers are plain text.
func unmatched(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, pattern := mux.Handler(r)
		if pattern != "" {
			// The mux itself, which sets the path's values for the handler
			mux.ServeHTTP(w, r)
			return
		}
		// What the mux would say: its status and, for a 405, the Allow header
		probe := &probeWriter{header: http.Header{}, status: http.StatusOK}
		handler.ServeHTTP(probe, r)
		if probe.status != http.StatusNotFound && probe.status != http.StatusMethodNotAllowed {
			// A redirect to the clean path, say: as it is
			handler.ServeHTTP(w, r)
			return
		}
		text := http.StatusText(probe.status)
		if allow := probe.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(probe.status)
		_, _ = w.Write([]byte(`{"detail":"` + text + `"}`))
	})
}

type probeWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (p *probeWriter) Header() http.Header         { return p.header }
func (p *probeWriter) Write(b []byte) (int, error) { return p.body.Write(b) }
func (p *probeWriter) WriteHeader(status int)      { p.status = status }

// allowUnknownProperties makes the request bodies take properties they don't know and ignore them
// (Huma refuses them with "additionalProperties": false). Dropping the keyword, not setting
// it to true, keeps "additionalProperties" out of the document's types. Called when every route is
// registered.
func allowUnknownProperties(r huma.Registry) {
	for _, schema := range r.Map() {
		if allowed, ok := schema.AdditionalProperties.(bool); ok && !allowed {
			schema.AdditionalProperties = nil
		}
	}
}

func newConfig() huma.Config {
	cfg := huma.DefaultConfig("Meal Planner API", "0.1.0")
	// No "$schema" property in response bodies: the answers are plain JSON
	cfg.CreateHooks = nil
	cfg.Transformers = append(cfg.Transformers, emptyLists)
	cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", func(t reflect.Type, hint string) string {
		name := huma.DefaultSchemaNamer(t, hint)
		if renamed, ok := schemaNames[name]; ok {
			return renamed
		}
		return name
	})
	return cfg
}

// schemaNames are the schemas FastAPI names otherwise than the Go types (the frontend's types carry the names): the
// names of the multipart bodies are those FastAPI makes of the route.
var schemaNames = map[string]string{
	"InboxAttachment": "Attachment",
	"Summary":         "RecipeSummary",
	"ScanForm":        "Body_add_scan_api_inbox_scans_post",
	"UploadForm":      "Body_upload_photo_api_recipes__recipe_id__photo_post",
}

// documentSchemas writes what Huma can't be told by a tag: the defaults Python's schemas have into the API's description (the frontend's types make a
// property with a default required, as the answer always has it). A key left out is the zero value in Go anyway; Huma
// has no tag for an empty default.
func documentSchemas(r huma.Registry) {
	// The draft is any JSON object (the field is an any, which Huma can't describe)
	r.Map()["InboxItemDetail"].Properties["draft"] = &huma.Schema{Type: "object", Nullable: true, AdditionalProperties: true}
	for _, name := range [][2]string{
		{"IngredientIn", "note"}, {"ShoppingExtraIn", "amount"}, {"RecipeIn", "notes"},
	} {
		r.Map()[name[0]].Properties[name[1]].Default = ""
	}
	for _, name := range [][2]string{
		{"RecipeIn", "ingredients"}, {"RecipeIn", "steps"}, {"RecipeIn", "tags"}, {"RecipeIn", "categories"},
	} {
		r.Map()[name[0]].Properties[name[1]].Default = []any{}
	}
	// Answers that refer to another schema and may be null (Huma's nullable tag can't mark a reference), as the
	// frontend's types have them
	for _, name := range [][2]string{
		{"EntryOut", "recipe"}, {"RecipeOut", "source_mail"}, {"RecipeOut", "original"}, {"ShoppingStateOut", "list"},
	} {
		ref := r.Map()[name[0]].Properties[name[1]]
		r.Map()[name[0]].Properties[name[1]] = &huma.Schema{AnyOf: []*huma.Schema{ref, {Type: "null"}}}
	}
}

// emptyLists is applied to every response body: a nil slice is sent as [], not null, so no route has to remember
// it. A field tagged nullable stays null when nil. The value is copied, never changed in place.
func emptyLists(_ huma.Context, _ string, v any) (any, error) {
	if v == nil {
		return v, nil
	}
	copied := reflect.New(reflect.TypeOf(v)).Elem()
	copied.Set(reflect.ValueOf(v))
	fillLists(copied, false)
	return copied.Interface(), nil
}

// fillLists walks v (settable) through structs, pointers, slices and maps. nullable: v is a field that may be null.
func fillLists(v reflect.Value, nullable bool) {
	switch v.Kind() {
	case reflect.Slice:
		if v.IsNil() {
			if !nullable && v.Type().Elem().Kind() != reflect.Uint8 {
				v.Set(reflect.MakeSlice(v.Type(), 0, 0))
			}
			return
		}
		// Elements are shared with the caller's slice: copy before changing them
		copied := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copied, v)
		for i := range copied.Len() {
			fillLists(copied.Index(i), false)
		}
		v.Set(copied)
	case reflect.Pointer:
		if !v.IsNil() {
			copied := reflect.New(v.Type().Elem())
			copied.Elem().Set(v.Elem())
			fillLists(copied.Elem(), false)
			v.Set(copied)
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		copied := reflect.MakeMapWithSize(v.Type(), v.Len())
		for _, key := range v.MapKeys() {
			elem := reflect.New(v.Type().Elem()).Elem()
			elem.Set(v.MapIndex(key))
			fillLists(elem, false)
			copied.SetMapIndex(key, elem)
		}
		v.Set(copied)
	case reflect.Struct:
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if field.IsExported() {
				fillLists(v.Field(i), field.Tag.Get("nullable") == "true")
			}
		}
	}
}
