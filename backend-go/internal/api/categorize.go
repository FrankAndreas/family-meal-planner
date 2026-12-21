package api

// The AI sorts recipes that have no category yet (categorize_api.py, spec 2026-11-05): parents only, several recipes
// per AI call, and never over categories someone set.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

const (
	// categorizeBatch is the recipes per AI call, and categorizeIngredients the ingredient names sent for each (title,
	// tags and names say enough; steps never go out).
	categorizeBatch       = 25
	categorizeIngredients = 15
)

// CategorizeIn is schemas.CategorizeIn: one recipe (asked from its page), or the next batch of recipes without
// categories.
type CategorizeIn struct {
	RecipeID *int64 `json:"recipe_id,omitempty" nullable:"true"`
}

// CategorizeLeft is schemas.CategorizeLeft.
type CategorizeLeft struct {
	Remaining int64 `json:"remaining"`
}

// CategorizeOut is schemas.CategorizeOut.
type CategorizeOut struct {
	CategorizeLeft
	Categorized int64 `json:"categorized"`
}

// untried are the live recipes without categories the AI hasn't been asked about yet, oldest first.
func untried(ctx context.Context, tx *q.Queries) ([]q.Recipe, error) {
	live, err := tx.LiveRecipes(ctx)
	if err != nil {
		return nil, err
	}
	var found []q.Recipe
	for _, r := range live {
		if len(categories.Clean(r.Categories.V)) == 0 && !r.AiCategorizedAt.Valid {
			found = append(found, r)
		}
	}
	return found, nil
}

func (s *server) registerCategorize() {
	tags := []string{"categories"}

	parentOnly(s, huma.Operation{
		OperationID: "categorize_left", Method: http.MethodGet, Path: "/api/recipes/categorize", Tags: tags,
		Summary: "Categorize Left",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body CategorizeLeft }, error) {
		left, err := untried(ctx, q.New(s.DB))
		return &struct{ Body CategorizeLeft }{CategorizeLeft{int64(len(left))}}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "categorize", Method: http.MethodPost, Path: "/api/recipes/categorize", Tags: tags,
		Summary: "Categorize", Description: "One batch: the recipe asked for, or the next recipes nobody sorted yet.",
	}, func(ctx context.Context, in *struct{ Body CategorizeIn }) (*struct{ Body CategorizeOut }, error) {
		// A write finishes when the client hangs up
		ctx = context.WithoutCancel(ctx)
		tx := q.New(s.DB)
		var batch []q.Recipe
		if in.Body.RecipeID != nil {
			r, err := recipes.Get(ctx, tx, *in.Body.RecipeID, false)
			if err != nil {
				return nil, apierr.Answer(err)
			}
			if len(categories.Clean(r.Categories.V)) > 0 {
				return nil, apierr.New(http.StatusBadRequest, "already_categorized", nil)
			}
			batch = []q.Recipe{r}
		} else {
			all, err := untried(ctx, tx)
			if err != nil {
				return nil, err
			}
			batch = all[:min(len(all), categorizeBatch)]
		}
		if len(batch) == 0 {
			return &struct{ Body CategorizeOut }{}, nil
		}
		sent := make([]ai.Recipe, len(batch))
		for i, r := range batch {
			ingredients, err := tx.IngredientsOfRecipe(ctx, r.ID)
			if err != nil {
				return nil, err
			}
			names := []string{}
			for _, ing := range ingredients[:min(len(ingredients), categorizeIngredients)] {
				names = append(names, ing.Name)
			}
			sent[i] = ai.Recipe{ID: r.ID, Title: r.Title, Tags: r.Tags.V, Ingredients: names}
		}
		call, err := s.takeCall(ctx, "categorize", nil, in.Body.RecipeID)
		if err != nil {
			return nil, err
		}
		answer, err := s.AI.Categorize(ctx, sent)
		if errors.Is(err, ai.ErrFailed) {
			return nil, apierr.New(http.StatusBadGateway, "categorize_failed", nil)
		} else if err != nil {
			return nil, err
		}
		var done int64
		now := stored.Time{Time: s.Now()}
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			if err := ai.SetTokens(ctx, tx, call, answer.Tokens); err != nil {
				return err
			}
			for _, asked := range batch {
				// Someone may have set categories while the AI was thinking: theirs stay
				r, err := tx.RecipeByID(ctx, asked.ID)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				} else if err != nil {
					return err
				}
				tried := stored.NullTime{V: now, Valid: true}
				if found := answer.Found[r.ID]; len(found) > 0 && len(categories.Clean(r.Categories.V)) == 0 {
					done++
					err = tx.SetRecipeCategorized(ctx, q.SetRecipeCategorizedParams{
						Categories: stored.AnyList{V: toAny(found)}, AiCategorizedAt: tried, UpdatedAt: now, ID: r.ID,
					})
				} else {
					err = tx.SetRecipeTried(ctx, q.SetRecipeTriedParams{AiCategorizedAt: tried, UpdatedAt: now, ID: r.ID})
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		left, err := untried(ctx, q.New(s.DB))
		if err != nil {
			return nil, err
		}
		return &struct{ Body CategorizeOut }{CategorizeOut{CategorizeLeft{int64(len(left))}, done}}, nil
	})
}
