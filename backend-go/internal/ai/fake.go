package ai

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
)

// Fake gives fixed answers for the browser tests (AI_FAKE=1); never used in production.
type Fake struct{}

type fakeIngredient struct {
	Amount int    `json:"amount"`
	Unit   string `json:"unit"`
	Name   string `json:"name"`
	Note   string `json:"note"`
}

// fakeRecipe is the answer for a recipe, in the key order ai.py's FakeClient writes it.
type fakeRecipe struct {
	Title        string           `json:"title"`
	Servings     int              `json:"servings"`
	ServingsUnit *string          `json:"servings_unit"`
	PrepMinutes  int              `json:"prep_minutes"`
	CookMinutes  int              `json:"cook_minutes"`
	Ingredients  []fakeIngredient `json:"ingredients"`
	Steps        []string         `json:"steps"`
	Tags         []string         `json:"tags"`
	Categories   []string         `json:"categories"`
	Uncertain    []string         `json:"uncertain"`
	ImageIndex   int              `json:"image_index"`
	Language     string           `json:"language"`
}

// Complete answers as FakeClient.complete does.
func (Fake) Complete(_ context.Context, content []Part) (Answer, error) {
	question := ""
	if len(content) > 0 {
		question = content[0].Text
	}
	if _, rest, ok := strings.Cut(question, translateMarker); ok {
		var data Text
		if err := json.Unmarshal([]byte(rest), &data); err != nil {
			return Answer{}, ErrFailed
		}
		if strings.Contains(question, into["en"]) {
			data.Title = "EN " + data.Title
		} else {
			data.Title = "DE " + data.Title
		}
		return fakeAnswer(data, 50), nil
	}
	if _, rest, ok := strings.Cut(question, categorizeMarker); ok {
		var asked []struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal([]byte(rest), &asked); err != nil {
			return Answer{}, ErrFailed
		}
		out := `{"999999": ["main"]`
		for _, r := range asked {
			out += `, "` + strconv.FormatInt(r.ID, 10) + `": ["main", "pizza"]`
		}
		tokens := int64(20)
		return Answer{Text: out + "}", Tokens: &tokens}, nil
	}
	return fakeAnswer(fakeRecipe{
		Title: "Fake-Risotto", Servings: 4, PrepMinutes: 10, CookMinutes: 25,
		Ingredients: []fakeIngredient{
			{300, "g", "Risottoreis", ""},
			{1, "l", "Bouillon", ""},
		},
		Steps: []string{"Reis andünsten.", "Bouillon nach und nach beigeben."}, Tags: []string{"vegi"},
		Categories: []string{"main", "pizza"}, Uncertain: []string{"1 l oder 1,2 l Bouillon?"}, Language: "de",
	}, 321), nil
}

// fakeAnswer is json.dumps(v), as Python writes it.
func fakeAnswer(v any, tokens int64) Answer {
	text, err := stored.Dumps(v)
	if err != nil {
		text = "{}"
	}
	return Answer{Text: text, Tokens: &tokens}
}
