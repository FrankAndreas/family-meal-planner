package ai_test

// tests/test_ai.py (the parts that don't go through the API; those are in the api package's ai_test.go). Invented data;
// the service is a fake HTTP server, never Infomaniak.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
)

var on = ai.Settings{Token: "tok-secret", ProductID: "prod-4711", Model: "m", CallsPerHour: 2}

func refusal(t *testing.T, err error) *apierr.Refused {
	t.Helper()
	var r *apierr.Refused
	if !errors.As(err, &r) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	return r
}

func TestOffWithoutToken(t *testing.T) {
	w := apitest.New(t)
	_, err := ai.TakeCall(context.Background(), w.DB, ai.Settings{CallsPerHour: 30}, time.Now(), 1, "import", nil, nil)
	if r := refusal(t, err); r.Code != "ai_off" || r.Status != 503 {
		t.Fatalf("refusal = %+v", r)
	}
}

func count(t *testing.T, w *apitest.World) (n int) {
	t.Helper()
	if err := w.DB.QueryRow("SELECT count(*) FROM ai_calls").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHourlyLimit(t *testing.T) {
	w := apitest.New(t)
	ctx, now := context.Background(), time.Now().UTC()
	one, two := int64(1), int64(2)
	if _, err := ai.TakeCall(ctx, w.DB, on, now, 1, "import", &one, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ai.TakeCall(ctx, w.DB, on, now, 1, "translate", nil, &two); err != nil {
		t.Fatal(err)
	}
	_, err := ai.TakeCall(ctx, w.DB, on, now, 1, "import", nil, nil)
	r := refusal(t, err)
	minutes, _ := r.Params["minutes"].(int)
	if r.Code != "ai_limit" || r.Status != 429 || minutes < 1 || minutes > 60 {
		t.Fatalf("refusal = %+v", r)
	}
	if n := count(t, w); n != 2 {
		t.Fatalf("%d calls, want 2", n)
	}
}

func TestOldCallsDontCount(t *testing.T) {
	w := apitest.New(t)
	now := time.Now().UTC()
	for range 5 {
		w.Exec(`INSERT INTO ai_calls (user_id, at, purpose) VALUES (1, ?, 'import')`, stored.Time{Time: now.Add(-2 * time.Hour)})
	}
	if _, err := ai.TakeCall(context.Background(), w.DB, on, now, 1, "import", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestZeroTurnsItOff(t *testing.T) {
	w := apitest.New(t)
	zero := on
	zero.CallsPerHour = 0
	_, err := ai.TakeCall(context.Background(), w.DB, zero, time.Now(), 1, "import", nil, nil)
	if r := refusal(t, err); r.Code != "ai_off" {
		t.Fatalf("refusal = %+v", r)
	}
}

// good is GOOD of the Python test.
var good = map[string]any{
	"title": "Risotto", "servings": 4, "servings_unit": nil,
	"ingredients": []any{map[string]any{"amount": 300, "unit": "g", "name": "Reis", "note": ""}},
	"steps":       []any{"Kochen"}, "tags": []any{"vegi"}, "uncertain": []any{"300 g oder 350 g Reis?"},
	"image_index": 1, "language": "de",
}

func with(more map[string]any) string {
	answer := map[string]any{}
	for k, v := range good {
		answer[k] = v
	}
	for k, v := range more {
		answer[k] = v
	}
	text, _ := json.Marshal(answer)
	return string(text)
}

func TestValidAnswer(t *testing.T) {
	got, err := ai.ValidateDraft(with(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Draft.Title != "Risotto" || len(got.Draft.Uncertain) != 1 || got.Draft.Uncertain[0] != "300 g oder 350 g Reis?" ||
		got.ImageIndex == nil || *got.ImageIndex != 1 {
		t.Fatalf("draft = %+v", got)
	}
	if got.Draft.Servings != 4 || got.ServingsAreInt {
		t.Fatalf("servings = %v (int %v): a given 4 is a float in Python", got.Draft.Servings, got.ServingsAreInt)
	}
}

func TestFencedJSONAccepted(t *testing.T) {
	got, err := ai.ValidateDraft("Hier:\n```json\n" + with(nil) + "\n```")
	if err != nil || got.Draft.Title != "Risotto" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestGarbageFails(t *testing.T) {
	for _, answer := range []string{"Ich habe leider kein Rezept gefunden.", `{"title": "Ris`, "[]", with(map[string]any{"title": ""})} {
		if _, err := ai.ValidateDraft(answer); !errors.Is(err, ai.ErrFailed) {
			t.Errorf("%q: err = %v, want ErrFailed", answer, err)
		}
	}
}

func TestUnknownUnitBecomesNote(t *testing.T) {
	answer := with(map[string]any{"ingredients": []any{map[string]any{"amount": 2, "unit": "cups", "name": "Mehl", "note": "gesiebt"}}})
	got, err := ai.ValidateDraft(answer)
	if err != nil {
		t.Fatal(err)
	}
	i := got.Draft.Ingredients[0]
	if i.Amount == nil || *i.Amount != 2 || i.Unit != nil || i.Name != "Mehl" || i.Note != "cups, gesiebt" {
		t.Fatalf("ingredient = %+v", i)
	}
}

func TestSizesCappedAndValuesCleaned(t *testing.T) {
	var many, steps []any
	for n := range 500 {
		many = append(many, map[string]any{"amount": -1, "unit": "g", "name": "Zutat " + string(rune('A'+n%26))})
	}
	for range 80 {
		steps = append(steps, "<script>alert(1)</script>")
	}
	got, err := ai.ValidateDraft(with(map[string]any{"servings": -3, "ingredients": many, "steps": steps, "image_index": "zwei"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Draft.Ingredients) != 100 || got.Draft.Ingredients[0].Amount != nil {
		t.Fatalf("ingredients: %d, first %+v", len(got.Draft.Ingredients), got.Draft.Ingredients[0])
	}
	if len(got.Draft.Steps) != 60 || got.Draft.Steps[0] != "<script>alert(1)</script>" {
		t.Fatalf("steps: %d", len(got.Draft.Steps))
	}
	if got.Draft.Servings != 4 || !got.ServingsAreInt || got.ImageIndex != nil {
		t.Fatalf("servings %v, image_index %v", got.Draft.Servings, got.ImageIndex)
	}
}

// logged is a logger that keeps what it is told.
func logged() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func TestClientErrorHidesSecrets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no: tok-secret prod-4711", http.StatusUnauthorized)
	}))
	defer server.Close()
	log, out := logged()
	client := &ai.Infomaniak{Settings: on, BaseURL: server.URL, Log: log}
	if _, err := client.Complete(context.Background(), []ai.Part{{Text: "hi"}}); !errors.Is(err, ai.ErrFailed) {
		t.Fatalf("err = %v, want ErrFailed", err)
	}
	if text := out.String(); !strings.Contains(text, "answered HTTP 401") || strings.Contains(text, "prod-4711") || strings.Contains(text, "tok-secret") {
		t.Fatalf("log = %q", text)
	}
}

func TestClientSendsTheQuestionAndReadsTheAnswer(t *testing.T) {
	var seen struct {
		Header http.Header
		Body   map[string]any
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Header = r.Header
		_ = json.NewDecoder(r.Body).Decode(&seen.Body)
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"choices": [{"message": {"content": "Hallo"}}], "usage": {"total_tokens": 42}}`)
	}))
	defer server.Close()
	client := &ai.Infomaniak{Settings: on, BaseURL: server.URL}
	answer, err := client.Complete(context.Background(), []ai.Part{{Text: "hi"}, {ImageURL: "data:image/jpeg;base64,AA=="}})
	if err != nil || answer.Text != "Hallo" || answer.Tokens == nil || *answer.Tokens != 42 {
		t.Fatalf("answer = %+v, %v", answer, err)
	}
	if seen.Header.Get("Authorization") != "Bearer tok-secret" {
		t.Errorf("Authorization = %q", seen.Header.Get("Authorization"))
	}
	message := seen.Body["messages"].([]any)[0].(map[string]any)
	content := message["content"].([]any)
	if seen.Body["temperature"] != 0.0 || seen.Body["model"] != "m" || message["role"] != "user" || len(content) != 2 ||
		content[1].(map[string]any)["image_url"].(map[string]any)["url"] != "data:image/jpeg;base64,AA==" {
		t.Fatalf("body = %v", seen.Body)
	}
}

// recorder is a Completer that keeps what it was asked and answers GOOD.
type recorder struct {
	content []ai.Part
}

func (r *recorder) Complete(_ context.Context, content []ai.Part) (ai.Answer, error) {
	r.content = content
	tokens := int64(1234)
	return ai.Answer{Text: with(nil), Tokens: &tokens}, nil
}

func TestRecipeFromAISendsTextAndImages(t *testing.T) {
	if err := pictures.Start(); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	got, err := ai.Service{C: rec}.Read(context.Background(), "Risotto für 4", [][]byte{apitest.JPEG(4000, 3000, 0, false), apitest.JPEG(40, 30, 0, false), []byte("kein Bild")})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.content) != 3 || rec.content[0].ImageURL != "" || rec.content[1].ImageURL == "" || rec.content[2].ImageURL == "" ||
		!strings.Contains(rec.content[0].Text, "Risotto für 4") {
		t.Fatalf("content = %v", rec.content)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(got.Raw), &raw); err != nil || raw["title"] != "Risotto" {
		t.Fatalf("raw = %q", got.Raw)
	}
	if len(got.Sent) != 2 || got.Sent[0] != 0 || got.Sent[1] != 1 || got.Draft.Title != "Risotto" || got.Tokens == nil || *got.Tokens != 1234 {
		t.Fatalf("result = %+v", got)
	}
}

func TestStringsWhereListsBelong(t *testing.T) {
	got, err := ai.ValidateDraft(with(map[string]any{
		"tags": "vegi", "steps": "Reis andünsten. Dann Bouillon.", "uncertain": "Menge?", "ingredients": map[string]any{"x": 1},
	}))
	if err != nil {
		t.Fatal(err)
	}
	d := got.Draft
	if len(d.Tags) != 1 || d.Tags[0] != "vegi" || len(d.Steps) != 1 || d.Steps[0] != "Reis andünsten. Dann Bouillon." ||
		len(d.Uncertain) != 1 || d.Uncertain[0] != "Menge?" || len(d.Ingredients) != 0 {
		t.Fatalf("draft = %+v", d)
	}
}

func TestDraftCategoriesCleaned(t *testing.T) {
	cleaned := func(more map[string]any) []string {
		got, err := ai.ValidateDraft(with(more))
		if err != nil {
			t.Fatal(err)
		}
		return got.Draft.Categories
	}
	if got := cleaned(map[string]any{"categories": []any{"snack", "pizza", "snack", 7}}); len(got) != 1 || got[0] != "snack" {
		t.Errorf("categories = %v", got)
	}
	if got := cleaned(nil); len(got) != 0 {
		t.Errorf("categories = %v", got)
	}
	// A lone word counts as a list of one, as for tags
	if got := cleaned(map[string]any{"categories": "main"}); len(got) != 1 || got[0] != "main" {
		t.Errorf("categories = %v", got)
	}
}

func TestPromptListsEveryCategory(t *testing.T) {
	var keys []string
	for _, line := range strings.Split(ai.CategoryGlosses, "\n") {
		key, _, _ := strings.Cut(line, ":")
		keys = append(keys, strings.TrimLeft(key, "- "))
	}
	if strings.Join(keys, ",") != strings.Join(categories.All, ",") {
		t.Fatalf("glosses list %v", keys)
	}
	if !strings.Contains(ai.RecipePrompt, "{glosses}") {
		t.Fatal("the recipe prompt has no place for the glosses")
	}
}

func TestUnreachableServiceIsAiFailed(t *testing.T) {
	// No answer at all (network, timeout) is the same failure as a refused call: the draft says the AI didn't work.
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer slow.Close()
	reset := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer reset.Close()
	for name, client := range map[string]*ai.Infomaniak{
		"no route": {Settings: on, BaseURL: closed.URL},
		"timeout":  {Settings: on, BaseURL: slow.URL, HTTP: &http.Client{Timeout: 50 * time.Millisecond}},
		"reset":    {Settings: on, BaseURL: reset.URL},
	} {
		log, out := logged()
		client.Log = log
		if _, err := client.Complete(context.Background(), []ai.Part{{Text: "hi"}}); !errors.Is(err, ai.ErrFailed) {
			t.Errorf("%s: err = %v, want ErrFailed", name, err)
		}
		if strings.Contains(out.String(), "tok-secret") || strings.Contains(out.String(), "127.0.0.1") {
			t.Errorf("%s: log = %q", name, out.String())
		}
	}
}

// garbage is an answer that is no JSON.
func TestGarbageAnswerFails(t *testing.T) {
	garbage := ai.CompleterFunc(func(context.Context, []ai.Part) (ai.Answer, error) {
		one := int64(1)
		return ai.Answer{Text: "Das sind Hauptgerichte.", Tokens: &one}, nil
	})
	_, err := ai.Service{C: garbage}.Categorize(context.Background(), []ai.Recipe{{ID: 1, Title: "A", Tags: []string{}, Ingredients: []string{}}})
	if !errors.Is(err, ai.ErrFailed) {
		t.Fatalf("err = %v, want ErrFailed", err)
	}
}

func TestFakeAnswersLikePythonsFake(t *testing.T) {
	fake := ai.Service{C: ai.Fake{}}
	ctx := context.Background()
	text := ai.Text{Title: "Rösti", Ingredients: []ai.NameNote{{Name: "Kartoffeln", Note: ""}}, Steps: []string{"Braten"}, Tags: []string{}}
	for lang, want := range map[string]string{"de": "DE Rösti", "en": "EN Rösti"} {
		got, err := fake.Translate(ctx, text, lang)
		if err != nil || got.Text.Title != want || got.Tokens == nil || *got.Tokens != 50 || len(got.Text.Ingredients) != 1 {
			t.Errorf("%s: %+v, %v", lang, got, err)
		}
	}
	found, err := fake.Categorize(ctx, []ai.Recipe{{ID: 7, Title: "A"}})
	if err != nil || len(found.Found) != 1 || strings.Join(found.Found[7], ",") != "main" || *found.Tokens != 20 {
		t.Errorf("categorize: %+v, %v", found, err)
	}
	read, err := fake.Read(ctx, "x", nil)
	if err != nil || read.Draft.Title != "Fake-Risotto" || *read.Tokens != 321 || *read.ImageIndex != 0 ||
		len(read.Draft.Ingredients) != 2 || strings.Join(read.Draft.Categories, ",") != "main" {
		t.Errorf("read: %+v, %v", read, err)
	}
	// The raw answer as json.dumps writes it
	if !strings.HasPrefix(read.Raw, `{"title": "Fake-Risotto", "servings": 4, "servings_unit": null, "prep_minutes": 10, `) ||
		!strings.Contains(read.Raw, `"steps": ["Reis and\u00fcnsten.", `) {
		t.Errorf("raw = %s", read.Raw)
	}
}

func TestNumbersAsPythonReadsThem(t *testing.T) {
	for _, tc := range []struct {
		servings any
		want     float64
		isInt    bool
	}{{"3", 3, false}, {" 2_5.5 ", 25.5, false}, {true, 1, false}, {"nan", 4, true}, {"1e3", 4, true}, {100, 100, false}, {101, 4, true}, {nil, 4, true}} {
		got, err := ai.ValidateDraft(with(map[string]any{"servings": tc.servings}))
		if err != nil || got.Draft.Servings != tc.want || got.ServingsAreInt != tc.isInt {
			t.Errorf("servings %v: %v (int %v), %v; want %v (int %v)", tc.servings, got.Draft.Servings, got.ServingsAreInt, err, tc.want, tc.isInt)
		}
	}
}
