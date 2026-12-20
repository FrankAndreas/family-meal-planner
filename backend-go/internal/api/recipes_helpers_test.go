package api_test

import (
	"net/http"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

// fields are a request body's keys.
type fields = map[string]any

// recipeBody is helpers.recipe_body: a recipe's JSON with what a test changes.
func recipeBody(title string, more ...fields) fields {
	body := fields{
		"title": title, "servings": 4, "ingredients": []any{fields{"amount": 400, "unit": "g", "name": "Hörnli"}},
		"steps": []any{"Kochen"}, "tags": []any{},
	}
	for _, m := range more {
		for k, v := range m {
			body[k] = v
		}
	}
	return body
}

// createRecipe is helpers.create_recipe: the recipe is made (201) and answered as JSON.
func createRecipe(t *testing.T, w *apitest.World, as *apitest.Person, title string, more ...fields) map[string]any {
	t.Helper()
	r := w.Do(http.MethodPost, "/api/recipes", recipeBody(title, more...), as)
	w.WantStatus(r, http.StatusCreated)
	return w.JSON(r)
}

const defaultTitle = "Älplermagronen"

// titlesOf are the titles of a list of recipes.
func titlesOf(w *apitest.World, r *http.Response) []string {
	found := []string{}
	for _, recipe := range w.List(r) {
		found = append(found, recipe["title"].(string))
	}
	return found
}

func idPath(r map[string]any, suffix string) string {
	return "/api/recipes/" + itoa(int64(r["id"].(float64))) + suffix
}

func strs(list any) []string {
	out := []string{}
	for _, v := range list.([]any) {
		out = append(out, v.(string))
	}
	return out
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func ingredientNames(got map[string]any) []string {
	var names []string
	for _, i := range got["ingredients"].([]any) {
		names = append(names, i.(map[string]any)["name"].(string))
	}
	return names
}
