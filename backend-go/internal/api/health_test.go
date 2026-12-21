package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/api"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
)

func get(h http.Handler, method, path string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// test_health
func TestHealth(t *testing.T) {
	rec := get(api.New(api.Deps{}), http.MethodGet, "/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"status":"ok"}` {
		t.Fatalf("body = %s, want {\"status\":\"ok\"}", got)
	}
}

// FastAPI's own answers: {"detail": "Not Found"} and {"detail": "Method Not Allowed"} with Allow.
func TestUnknownPathsAndMethods(t *testing.T) {
	h := api.New(api.Deps{})
	rec := get(h, http.MethodGet, "/nope")
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != `{"detail":"Not Found"}` ||
		rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("GET /nope = %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	rec = get(h, http.MethodPost, "/health")
	if rec.Code != http.StatusMethodNotAllowed || strings.TrimSpace(rec.Body.String()) != `{"detail":"Method Not Allowed"}` ||
		rec.Header().Get("Content-Type") != "application/json" || !strings.Contains(rec.Header().Get("Allow"), "GET") {
		t.Errorf("POST /health = %d %q, Allow %q", rec.Code, rec.Body.String(), rec.Header().Get("Allow"))
	}
	if rec = get(h, http.MethodGet, "/api/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/nope = %d", rec.Code)
	}
}

func TestCORS(t *testing.T) {
	const origin = "http://localhost:5173"
	// Off without CORS_ORIGINS: nothing is added, a preflight is no route
	off := get(api.New(api.Deps{}), http.MethodGet, "/health", "Origin", origin)
	if off.Header().Get("Access-Control-Allow-Origin") != "" || off.Header().Get("Access-Control-Expose-Headers") != "" {
		t.Errorf("CORS headers without CORS_ORIGINS: %v", off.Header())
	}
	if pre := get(api.New(api.Deps{}), http.MethodOptions, "/health", "Origin", origin,
		"Access-Control-Request-Method", "GET"); pre.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("a preflight is answered without CORS_ORIGINS: %d %v", pre.Code, pre.Header())
	}
	// With it, the origin is allowed and X-New-Token is exposed
	on := api.New(api.Deps{Settings: config.Settings{CORSOrigins: []string{origin}}})
	rec := get(on, http.MethodGet, "/health", "Origin", origin)
	if rec.Header().Get("Access-Control-Allow-Origin") != origin ||
		rec.Header().Get("Access-Control-Expose-Headers") != "X-New-Token" || rec.Code != http.StatusOK {
		t.Errorf("simple request: %d %v", rec.Code, rec.Header())
	}
	if other := get(on, http.MethodGet, "/health", "Origin", "http://evil.example"); other.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another origin is allowed: %v", other.Header())
	}
	pre := get(on, http.MethodOptions, "/health", "Origin", origin, "Access-Control-Request-Method", "PATCH",
		"Access-Control-Request-Headers", "x-requested-with,authorization")
	if pre.Code != http.StatusOK || pre.Header().Get("Access-Control-Allow-Origin") != origin ||
		!strings.Contains(pre.Header().Get("Access-Control-Allow-Methods"), "PATCH") ||
		pre.Header().Get("Access-Control-Allow-Headers") != "x-requested-with,authorization" {
		t.Errorf("preflight: %d %v", pre.Code, pre.Header())
	}
}

// The document the frontend's types are held against (scripts/compare-api-types.sh): the schemas have the names
// FastAPI gives them, and a property with a default is documented with it.
func TestDocumentIsTheMealPlannerAPI(t *testing.T) {
	doc, err := api.Document()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"title": "Meal Planner API"`, `"/health"`, `"RecipeSummary"`, `"Attachment"`,
		`"Body_add_scan_api_inbox_scans_post"`, `"Body_upload_photo_api_recipes__recipe_id__photo_post"`} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("document lacks %s", want)
		}
	}
	for _, unwanted := range []string{`"Summary"`, `"InboxAttachment"`, `"ScanForm"`, `"UploadForm"`} {
		if strings.Contains(string(doc), unwanted) {
			t.Errorf("document has %s", unwanted)
		}
	}
}
