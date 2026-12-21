package api_test

// tests/test_categorize.py: the AI sorts recipes without a category. Invented data; the AI is a fake of the test's own.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

// sorter is the `sorter` fixture: the AI switched on, answering like the fake ("main" for every recipe sent, plus junk
// to be ignored), and what it was sent.
type sorter struct {
	ai.Client
	sent [][]ai.Recipe
	// categorize replaces the answer (nil: the fake's)
	categorize func(recipes []ai.Recipe) (ai.Categories, error)
}

func (s *sorter) Categorize(ctx context.Context, recipes []ai.Recipe) (ai.Categories, error) {
	s.sent = append(s.sent, recipes)
	if s.categorize != nil {
		return s.categorize(recipes)
	}
	return s.Client.Categorize(ctx, recipes)
}

func newSorting(t *testing.T, options ...apitest.Option) (*apitest.World, *sorter) {
	s := &sorter{Client: ai.Service{C: ai.Fake{}}}
	return apitest.New(t, append([]apitest.Option{apitest.WithAIOn(0), apitest.WithAI(s)}, options...)...), s
}

func sortBatch(w *apitest.World, as *apitest.Person, body fields) *http.Response {
	return w.Do(http.MethodPost, "/api/recipes/categorize", body, as)
}

func categoriesOf(w *apitest.World, recipe map[string]any) []string {
	return strs(w.JSON(w.Get(idPath(recipe, ""), w.Admin))["categories"])
}

func counts(w *apitest.World, r *http.Response) (done, remaining float64) {
	got := w.JSON(r)
	return got["categorized"].(float64), got["remaining"].(float64)
}

func remaining(w *apitest.World) any {
	return w.JSON(w.Get("/api/recipes/categorize", w.Admin))["remaining"]
}

func wantCounts(t *testing.T, w *apitest.World, r *http.Response, categorized, left float64) {
	t.Helper()
	w.WantStatus(r, http.StatusOK)
	if done, remaining := counts(w, r); done != categorized || remaining != left {
		t.Fatalf("categorized %v, remaining %v; want %v, %v", done, remaining, categorized, left)
	}
}

func TestBatchFillsUntried(t *testing.T) {
	w, s := newSorting(t)
	a := createRecipe(t, w, w.Admin, "A", fields{"tags": []any{"vegi"}})
	b := createRecipe(t, w, w.Admin, "B", fields{"categories": []any{"dessert"}})
	c := createRecipe(t, w, w.Admin, "C")
	if got := remaining(w); got != 2.0 {
		t.Fatalf("remaining = %v, want 2", got)
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 2, 0)
	for n, want := range [][]string{{"main"}, {"dessert"}, {"main"}} {
		if got := categoriesOf(w, []map[string]any{a, b, c}[n]); !sameList(got, want) {
			t.Errorf("categories %d = %v, want %v", n, got, want)
		}
	}
	if got := remaining(w); got != 0.0 {
		t.Fatalf("remaining = %v, want 0", got)
	}
	rows, err := w.DB.Query(`SELECT purpose, user_id IS NOT NULL FROM ai_calls`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var purpose string
		var hasUser bool
		if err := rows.Scan(&purpose, &hasUser); err != nil || purpose != "categorize" || !hasUser {
			t.Fatalf("call = %s %v, %v", purpose, hasUser, err)
		}
		n++
	}
	if n != 1 {
		t.Fatalf("%d calls, want 1", n)
	}
	first := s.sent[0]
	if len(first) != 2 || first[0].Title != "A" || first[1].Title != "C" || !sameList(first[0].Tags, []string{"vegi"}) ||
		!sameList(first[0].Ingredients, []string{"Hörnli"}) {
		t.Fatalf("sent = %+v", first)
	}
}

func TestOnlyTitleTagsAndIngredientNamesSent(t *testing.T) {
	w, s := newSorting(t)
	var many []any
	for n := range 20 {
		many = append(many, fields{"amount": n + 1, "unit": "g", "name": "Zutat " + strconv.Itoa(n), "note": "geheim"})
	}
	createRecipe(t, w, w.Admin, "A", fields{"ingredients": many, "steps": []any{"Geheimer Schritt"}, "notes": "Notiz"})
	sortBatch(w, w.Admin, fields{})
	raw, _ := json.Marshal(s.sent[0][0])
	var keys map[string]any
	_ = json.Unmarshal(raw, &keys)
	if len(keys) != 4 || keys["id"] == nil || keys["title"] == nil || keys["tags"] == nil || keys["ingredients"] == nil {
		t.Fatalf("sent %v", keys)
	}
	var want []string
	for n := range 15 {
		want = append(want, "Zutat "+strconv.Itoa(n))
	}
	if !sameList(s.sent[0][0].Ingredients, want) {
		t.Fatalf("ingredients = %v", s.sent[0][0].Ingredients)
	}
}

func TestBatchSize(t *testing.T) {
	w, _ := newSorting(t)
	for n := range 30 {
		createRecipe(t, w, w.Admin, "R"+strconv.Itoa(n))
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 25, 5)
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 5, 0)
}

// answering is a service that answers every question with the same text.
func answering(answer any) ai.Client {
	return ai.Service{C: ai.CompleterFunc(func(context.Context, []ai.Part) (ai.Answer, error) {
		text, _ := json.Marshal(answer)
		five := int64(5)
		return ai.Answer{Text: string(text), Tokens: &five}, nil
	})}
}

func TestUnknownIdsAndKeysIgnored(t *testing.T) {
	// The answer names ids that are known only once the recipes are made: the service answers from a variable
	var answer map[string]any
	service := ai.Service{C: ai.CompleterFunc(func(context.Context, []ai.Part) (ai.Answer, error) {
		text, _ := json.Marshal(answer)
		five := int64(5)
		return ai.Answer{Text: string(text), Tokens: &five}, nil
	})}
	w := apitest.New(t, apitest.WithAIOn(0), apitest.WithAI(service))
	other := createRecipe(t, w, w.Admin, "Schon tot")
	r := createRecipe(t, w, w.Admin, "A")
	w.WantStatus(w.Do(http.MethodDelete, idPath(other, ""), nil, w.Admin), http.StatusNoContent)
	answer = map[string]any{
		strconv.Itoa(int(r["id"].(float64))): []any{"pizza", "soup"}, strconv.Itoa(int(other["id"].(float64))): []any{"main"},
		"999999": []any{"main"}, "x": "y",
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 1, 0)
	if got := categoriesOf(w, r); !sameList(got, []string{"soup"}) {
		t.Fatalf("categories = %v", got)
	}
	if got := w.JSON(w.Get(idPath(other, ""), w.Admin))["categories"]; len(got.([]any)) != 0 {
		t.Fatalf("the deleted recipe's categories = %v", got)
	}
}

func TestNotSentAgain(t *testing.T) {
	w, s := newSorting(t)
	r := createRecipe(t, w, w.Admin, "Rätsel")
	// The AI names the recipe, but finds no category for it
	s.categorize = func([]ai.Recipe) (ai.Categories, error) {
		three := int64(3)
		return ai.Categories{Found: map[int64][]string{int64(r["id"].(float64)): {}}, Tokens: &three}, nil
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 0, 0)
	if got := categoriesOf(w, r); len(got) != 0 {
		t.Fatalf("categories = %v", got)
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 0, 0)
	if len(s.sent) != 1 {
		t.Fatalf("the AI was asked %d times, want 1", len(s.sent))
	}
}

func TestEmptyBatchNoCall(t *testing.T) {
	w, s := newSorting(t)
	createRecipe(t, w, w.Admin, "A", fields{"categories": []any{"main"}})
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 0, 0)
	var calls int
	if err := w.DB.QueryRow(`SELECT count(*) FROM ai_calls`).Scan(&calls); err != nil || len(s.sent) != 0 || calls != 0 {
		t.Fatalf("asked %d times, %d calls, %v", len(s.sent), calls, err)
	}
}

func TestEditedMeanwhileNotOverwritten(t *testing.T) {
	w, s := newSorting(t)
	r := createRecipe(t, w, w.Admin, "A")
	s.categorize = func([]ai.Recipe) (ai.Categories, error) {
		w.Exec(`UPDATE recipes SET categories = '["soup"]' WHERE id = ?`, int64(r["id"].(float64)))
		three := int64(3)
		return ai.Categories{Found: map[int64][]string{int64(r["id"].(float64)): {"main"}}, Tokens: &three}, nil
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{}), 0, 0)
	if got := categoriesOf(w, r); !sameList(got, []string{"soup"}) {
		t.Fatalf("categories = %v", got)
	}
}

func TestSingleRecipeIgnoresTried(t *testing.T) {
	w, _ := newSorting(t)
	r := createRecipe(t, w, w.Admin, "A")
	w.Exec(`UPDATE recipes SET ai_categorized_at = '2026-12-01 10:00:00.000000' WHERE id = ?`, int64(r["id"].(float64)))
	if got := remaining(w); got != 0.0 {
		t.Fatalf("remaining = %v, want 0", got)
	}
	wantCounts(t, w, sortBatch(w, w.Admin, fields{"recipe_id": r["id"]}), 1, 0)
	if got := categoriesOf(w, r); !sameList(got, []string{"main"}) {
		t.Fatalf("categories = %v", got)
	}
	w.WantError(sortBatch(w, w.Admin, fields{"recipe_id": r["id"]}), http.StatusBadRequest, "already_categorized")
}

func TestSingleRecipeMustExist(t *testing.T) {
	w, _ := newSorting(t)
	r := createRecipe(t, w, w.Admin, "A")
	w.WantStatus(w.Do(http.MethodDelete, idPath(r, ""), nil, w.Admin), http.StatusNoContent)
	for _, id := range []any{r["id"], 424242} {
		if got := sortBatch(w, w.Admin, fields{"recipe_id": id}); got.StatusCode != http.StatusNotFound {
			t.Errorf("recipe %v: %d, want 404", id, got.StatusCode)
		}
	}
}

func TestFailedAnswerMarksNothing(t *testing.T) {
	w, s := newSorting(t)
	r := createRecipe(t, w, w.Admin, "A")
	s.categorize = func([]ai.Recipe) (ai.Categories, error) { return ai.Categories{}, ai.ErrFailed }
	w.WantError(sortBatch(w, w.Admin, fields{}), http.StatusBadGateway, "categorize_failed")
	if got := remaining(w); got != 1.0 {
		t.Fatalf("remaining = %v, want 1", got)
	}
	if got := categoriesOf(w, r); len(got) != 0 {
		t.Fatalf("categories = %v", got)
	}
}

func TestChildrenRefused(t *testing.T) {
	w, _ := newSorting(t)
	kid := w.Child("Lena")
	if got := sortBatch(w, kid, fields{}); got.StatusCode != http.StatusForbidden {
		t.Errorf("POST: %d, want 403", got.StatusCode)
	}
	if got := w.Get("/api/recipes/categorize", kid); got.StatusCode != http.StatusForbidden {
		t.Errorf("GET: %d, want 403", got.StatusCode)
	}
}

func TestCategorizeAiOff(t *testing.T) {
	w := apitest.New(t)
	createRecipe(t, w, w.Admin, "A")
	w.WantError(sortBatch(w, w.Admin, fields{}), http.StatusServiceUnavailable, "ai_off")
}

func TestCategorizeHourlyLimit(t *testing.T) {
	w, _ := newSorting(t, apitest.WithAIOn(1))
	for n := range 30 {
		createRecipe(t, w, w.Admin, "R"+strconv.Itoa(n))
	}
	w.WantStatus(sortBatch(w, w.Admin, fields{}), http.StatusOK)
	r := sortBatch(w, w.Admin, fields{})
	detail, _ := w.Detail(r).(map[string]any)
	if r.StatusCode != http.StatusTooManyRequests || detail["code"] != "ai_limit" {
		t.Fatalf("second batch: %d %v", r.StatusCode, detail)
	}
	if got := remaining(w); got != 5.0 {
		t.Fatalf("remaining = %v, want 5", got)
	}
}

func TestAnswerNamingNoAskedRecipeFails(t *testing.T) {
	// An answer that names none of the recipes sent is a failed answer, not "found nothing for all of them".
	for _, answer := range []any{
		map[string]any{"recipes": []any{map[string]any{"id": 1, "categories": []any{"main"}}}},
		map[string]any{"id 1": []any{"main"}},
		map[string]any{},
	} {
		w := apitest.New(t, apitest.WithAIOn(0), apitest.WithAI(answering(answer)))
		createRecipe(t, w, w.Admin, "A")
		createRecipe(t, w, w.Admin, "B")
		w.WantError(sortBatch(w, w.Admin, fields{}), http.StatusBadGateway, "categorize_failed")
		if got := remaining(w); got != 2.0 {
			t.Errorf("answer %v: remaining = %v, want 2", answer, got)
		}
	}
}
