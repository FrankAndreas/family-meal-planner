package api_test

// tests/test_translate.py. Invented data; the AI is a fake of the test's own.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
)

// translator is the `translator` fixture: a fake service that answers a translation with the next of its answers (a
// function of the text it was sent), or with the default.
type translator struct {
	answers  []func(data map[string]any) map[string]any
	received []map[string]any
}

func (tr *translator) Complete(_ context.Context, content []ai.Part) (ai.Answer, error) {
	_, rest, _ := strings.Cut(content[0].Text, "TRANSLATE:")
	var data map[string]any
	if err := json.Unmarshal([]byte(rest), &data); err != nil {
		return ai.Answer{}, err
	}
	tr.received = append(tr.received, data)
	var out map[string]any
	if len(tr.answers) > 0 {
		out, tr.answers = tr.answers[0](data), tr.answers[1:]
	} else {
		out = map[string]any{
			"title": "Pfannkuchen",
			"ingredients": []any{
				map[string]any{"name": "Mehl", "note": "gesiebt"}, map[string]any{"name": "Milch", "note": ""},
			},
			"steps": []any{"Alles verrühren."}, "notes": "",
		}
	}
	text, _ := json.Marshal(out)
	tokens := int64(77)
	return ai.Answer{Text: string(text), Tokens: &tokens}, nil
}

func (tr *translator) answer(f func(data map[string]any) map[string]any) {
	tr.answers = append(tr.answers, f)
}

func newTranslating(t *testing.T, more ...apitest.Option) (*apitest.World, *translator) {
	tr := &translator{}
	options := append([]apitest.Option{apitest.WithAIOn(0), apitest.WithAI(ai.Service{C: tr})}, more...)
	return apitest.New(t, options...), tr
}

func english(t *testing.T, w *apitest.World) map[string]any {
	return createRecipe(t, w, w.Admin, "Pancakes", fields{
		"language": "en",
		"ingredients": []any{
			fields{"amount": 200, "unit": "g", "name": "flour", "note": "sifted"}, fields{"amount": 3, "unit": "dl", "name": "milk"},
		},
		"steps": []any{"Mix everything."},
	})
}

func translate(w *apitest.World, r map[string]any, as *apitest.Person) *http.Response {
	return w.Do(http.MethodPost, idPath(r, "/translate"), nil, as)
}

func TestTranslateKeepsAmountsAndOriginal(t *testing.T) {
	w, _ := newTranslating(t)
	r := english(t, w)
	out := translate(w, r, w.Admin)
	w.WantStatus(out, http.StatusOK)
	got := w.JSON(out)
	if got["title"] != "Pfannkuchen" || got["language"] != "de" || !sameList(strs(got["steps"]), []string{"Alles verrühren."}) {
		t.Fatalf("recipe = %v", got)
	}
	want := [][4]any{{200.0, "g", "Mehl", "gesiebt"}, {3.0, "dl", "Milch", ""}}
	for n, i := range got["ingredients"].([]any) {
		i := i.(map[string]any)
		if [4]any{i["amount"], i["unit"], i["name"], i["note"]} != want[n] {
			t.Errorf("ingredient %d = %v", n, i)
		}
	}
	original := got["original"].(map[string]any)
	first := original["ingredients"].([]any)[0].(map[string]any)
	if original["title"] != "Pancakes" || original["language"] != "en" || len(first) != 2 || first["name"] != "flour" || first["note"] != "sifted" {
		t.Fatalf("original = %v", original)
	}
	var purpose string
	var recipe, tokens int64
	var calls int
	if err := w.DB.QueryRow(`SELECT count(*) FROM ai_calls`).Scan(&calls); err != nil || calls != 1 {
		t.Fatalf("calls = %d, %v", calls, err)
	}
	if err := w.DB.QueryRow(`SELECT purpose, recipe_id, tokens FROM ai_calls`).Scan(&purpose, &recipe, &tokens); err != nil {
		t.Fatal(err)
	}
	if purpose != "translate" || recipe != int64(r["id"].(float64)) || tokens != 77 {
		t.Fatalf("call = %s %d %d", purpose, recipe, tokens)
	}
}

func TestSecondTranslationKeepsFirstOriginal(t *testing.T) {
	w, _ := newTranslating(t)
	r := english(t, w)
	translate(w, r, w.Admin)
	body := fields{
		"title": r["title"], "servings": r["servings"], "steps": r["steps"], "tags": r["tags"], "language": "en",
		"ingredients": []any{fields{"amount": 200, "unit": "g", "name": "flour"}, fields{"amount": 3, "unit": "dl", "name": "milk"}},
	}
	w.WantStatus(w.Do(http.MethodPut, idPath(r, ""), body, w.Admin), http.StatusOK)
	again := w.JSON(translate(w, r, w.Admin))
	if again["original"].(map[string]any)["title"] != "Pancakes" {
		t.Fatalf("original = %v", again["original"])
	}
}

func TestIngredientCountMustMatch(t *testing.T) {
	w, tr := newTranslating(t)
	r := english(t, w)
	tr.answer(func(data map[string]any) map[string]any {
		data["ingredients"] = data["ingredients"].([]any)[:1]
		return data
	})
	w.WantError(translate(w, r, w.Admin), http.StatusBadGateway, "ai_failed")
	if got := w.JSON(w.Get(idPath(r, ""), w.Admin)); got["title"] != "Pancakes" {
		t.Fatalf("title = %v", got["title"])
	}
}

func TestAlreadyGerman(t *testing.T) {
	w, _ := newTranslating(t)
	r := createRecipe(t, w, w.Admin, defaultTitle, fields{"language": "de"})
	if r["translate_into"] != nil || english(t, w)["translate_into"] != "de" {
		t.Fatalf("translate_into: %v, %v", r["translate_into"], english(t, w)["translate_into"])
	}
	w.WantError(translate(w, r, w.Admin), http.StatusBadRequest, "already_translated")
}

func TestAnEnglishFamilyTranslatesIntoEnglish(t *testing.T) {
	w, tr := newTranslating(t, apitest.WithSettings(func(s *config.Settings) { s.DefaultLanguage = "en" }))
	tr.answer(func(data map[string]any) map[string]any {
		data["title"] = "Rösti, in English"
		return data
	})
	german := createRecipe(t, w, w.Admin, "Rösti", fields{"language": "de"})
	if german["translate_into"] != "en" || english(t, w)["translate_into"] != nil {
		t.Fatalf("translate_into: %v", german["translate_into"])
	}
	got := w.JSON(translate(w, german, w.Admin))
	if got["language"] != "en" || got["original"].(map[string]any)["language"] != "de" || got["title"] != "Rösti, in English" {
		t.Fatalf("recipe = %v", got)
	}
}

func TestTranslateParentsOnly(t *testing.T) {
	w, _ := newTranslating(t)
	r := english(t, w)
	lena := w.Child("Lena")
	if got := translate(w, r, lena); got.StatusCode != http.StatusForbidden {
		t.Fatalf("a child's translation: %d, want 403", got.StatusCode)
	}
}

func TestTranslateAiOff(t *testing.T) {
	w := apitest.New(t)
	r := english(t, w)
	w.WantError(translate(w, r, w.Admin), http.StatusServiceUnavailable, "ai_off")
}

func TestTagsAreTranslatedInTheFamilysSpelling(t *testing.T) {
	w, tr := newTranslating(t)
	createRecipe(t, w, w.Admin, "Rösti", fields{"tags": []any{"Vegi"}})
	r := createRecipe(t, w, w.Admin, "Pancakes", fields{
		"language": "en", "tags": []any{"vegetarian", "breakfast"},
		"ingredients": []any{fields{"amount": 200, "unit": "g", "name": "flour"}, fields{"amount": 3, "unit": "dl", "name": "milk"}},
	})
	tr.answer(func(data map[string]any) map[string]any {
		data["tags"] = []any{"vegi", "Frühstück"}
		return data
	})
	got := w.JSON(translate(w, r, w.Admin))
	if !sameList(strs(got["tags"]), []string{"Vegi", "Frühstück"}) ||
		!sameList(strs(got["original"].(map[string]any)["tags"]), []string{"vegetarian", "breakfast"}) {
		t.Fatalf("tags = %v, original %v", got["tags"], got["original"])
	}
}

func TestTagsThatDontFitStay(t *testing.T) {
	w, tr := newTranslating(t)
	r := createRecipe(t, w, w.Admin, "Pancakes", fields{
		"language": "en", "tags": []any{"breakfast", "quick"},
		"ingredients": []any{fields{"amount": 200, "unit": "g", "name": "flour"}, fields{"amount": 3, "unit": "dl", "name": "milk"}},
	})
	tr.answer(func(data map[string]any) map[string]any {
		data["tags"] = []any{"Frühstück"}
		return data
	})
	got := w.JSON(translate(w, r, w.Admin))
	if !sameList(strs(got["tags"]), []string{"breakfast", "quick"}) {
		t.Fatalf("tags = %v", got["tags"])
	}
}

func TestTranslationKeepsCategories(t *testing.T) {
	w, tr := newTranslating(t)
	tr.answer(func(data map[string]any) map[string]any {
		return map[string]any{
			"title": "Pfannkuchen", "ingredients": []any{map[string]any{"name": "Mehl", "note": ""}, map[string]any{"name": "Milch", "note": ""}},
			"steps": []any{"Mixen."}, "notes": "",
		}
	})
	r := createRecipe(t, w, w.Admin, "Pancakes", fields{
		"language": "en", "categories": []any{"main"},
		"ingredients": []any{fields{"amount": 1, "name": "flour"}, fields{"amount": 1, "name": "milk"}},
	})
	got := w.JSON(translate(w, r, w.Admin))
	if !sameList(strs(got["categories"]), []string{"main"}) {
		t.Fatalf("categories = %v", got["categories"])
	}
	if _, has := tr.received[0]["categories"]; has {
		t.Fatalf("sent %v: the categories don't go out", tr.received[0])
	}
}
