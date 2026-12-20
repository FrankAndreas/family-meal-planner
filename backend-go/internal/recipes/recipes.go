// Package recipes is the recipe collection, for every part of the app: finding recipes, and their ratings and
// favourites (recipes.py, stats.py).
package recipes

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// Summary is a recipe as the lists show it (schemas.RecipeSummary). Fields in Python's order.
type Summary struct {
	ID           int64    `json:"id"`
	Title        string   `json:"title"`
	PhotoURL     *string  `json:"photo_url" nullable:"true"`
	Tags         []string `json:"tags"`
	Categories   []string `json:"categories" enum:"breakfast,apero,starter,soup,salad,main,side,dessert,baking,snack"`
	Servings     float64  `json:"servings"`
	ServingsUnit *string  `json:"servings_unit" nullable:"true"`
	TotalMinutes *int64   `json:"total_minutes" nullable:"true"`
	RatingAvg    *float64 `json:"rating_avg" nullable:"true"`
	RatingCount  int64    `json:"rating_count"`
	MyRating     *int64   `json:"my_rating" nullable:"true"`
	MyFavorite   bool     `json:"my_favorite"`
	// How many people marked it
	FavoriteCount int64   `json:"favorite_count"`
	LastEaten     *string `json:"last_eaten" nullable:"true" format:"date"`
	TimesEaten    int64   `json:"times_eaten"`
}

// Rating is one person's stars for a recipe.
type Rating struct {
	UserID  int64
	Name    string
	NameKey string
	Stars   int64
}

// Eaten is when a recipe was last eaten (YYYY-MM-DD, "" never) and how often.
type Eaten struct {
	Last  string
	Times int64
}

// Votes are the ratings and favourites of many recipes, loaded in three queries (for lists).
type Votes struct {
	// Ratings of a recipe, by the name's key of who gave them
	Ratings   map[int64][]Rating
	Favorites map[int64]map[int64]bool
	Eaten     map[int64]Eaten
}

// LoadVotes loads the ratings, favourites and times eaten of the recipes. today is the family's today (YYYY-MM-DD):
// an entry counts as eaten on a day before it, and not marked as skipped; tonight's dinner hasn't happened yet.
func LoadVotes(ctx context.Context, tx *q.Queries, ids []int64, today string) (*Votes, error) {
	v := &Votes{Ratings: map[int64][]Rating{}, Favorites: map[int64]map[int64]bool{}, Eaten: map[int64]Eaten{}}
	if len(ids) == 0 {
		return v, nil
	}
	ratings, err := tx.RatingsOfRecipes(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range ratings {
		v.Ratings[r.RecipeID] = append(v.Ratings[r.RecipeID], Rating{r.UserID, r.Name, r.NameKey, r.Stars})
	}
	favorites, err := tx.FavoritesOfRecipes(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, f := range favorites {
		if v.Favorites[f.RecipeID] == nil {
			v.Favorites[f.RecipeID] = map[int64]bool{}
		}
		v.Favorites[f.RecipeID][f.UserID] = true
	}
	nullable := make([]sql.NullInt64, len(ids))
	for i, id := range ids {
		nullable[i] = sql.NullInt64{Int64: id, Valid: true}
	}
	eaten, err := tx.EatenStats(ctx, q.EatenStatsParams{Today: today, Ids: nullable})
	if err != nil {
		return nil, err
	}
	for _, e := range eaten {
		v.Eaten[e.RecipeID.Int64] = Eaten{Last: e.LastEaten, Times: e.Times}
	}
	return v, nil
}

// PhotoURL is the address of the recipe's photo, nil for none.
func PhotoURL(r q.Recipe) *string {
	if !r.Photo.Valid || r.Photo.String == "" {
		return nil
	}
	url := "/api/photos/" + r.Photo.String
	return &url
}

// TotalMinutes is the time it takes, nil if neither is known.
func TotalMinutes(r q.Recipe) *int64 {
	if !r.PrepMinutes.Valid && !r.CookMinutes.Valid {
		return nil
	}
	total := r.PrepMinutes.Int64 + r.CookMinutes.Int64
	return &total
}

// round2 is Python's round(x, 2): the exactly rounded decimal, ties to even.
func round2(x float64) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return r
}

// Summary is the recipe as person `me` sees it.
func (v *Votes) Summary(r q.Recipe, me int64) Summary {
	ratings := v.Ratings[r.ID]
	favorites := v.Favorites[r.ID]
	out := Summary{
		ID: r.ID, Title: r.Title, PhotoURL: PhotoURL(r), Tags: r.Tags.V, Categories: categories.Clean(r.Categories.V),
		Servings: r.Servings, TotalMinutes: TotalMinutes(r), RatingCount: int64(len(ratings)),
		MyFavorite: favorites[me], FavoriteCount: int64(len(favorites)), TimesEaten: v.Eaten[r.ID].Times,
	}
	if r.ServingsUnit.Valid {
		out.ServingsUnit = &r.ServingsUnit.String
	}
	if len(ratings) > 0 {
		var sum int64
		for _, rating := range ratings {
			sum += rating.Stars
			if rating.UserID == me {
				stars := rating.Stars
				if out.MyRating == nil {
					out.MyRating = &stars
				}
			}
		}
		avg := round2(float64(sum) / float64(len(ratings)))
		out.RatingAvg = &avg
	}
	if last := v.Eaten[r.ID].Last; last != "" {
		out.LastEaten = &last
	}
	return out
}

// Get is get_recipe: the recipe, or 404 recipe_not_found; a deleted one only with allowDeleted.
func Get(ctx context.Context, tx *q.Queries, id int64, allowDeleted bool) (q.Recipe, error) {
	r, err := tx.RecipeByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.DeletedAt.Valid && !allowDeleted {
		return q.Recipe{}, apierr.Missing("recipe_not_found", nil)
	}
	return r, err
}

// Live is a recipe that is not deleted, with its ingredients.
type Live struct {
	q.Recipe
	Ingredients []q.RecipeIngredient
}

// LiveRecipes is live_recipes: the recipes that are not deleted, with their ingredients (two queries).
func LiveRecipes(ctx context.Context, tx *q.Queries) ([]Live, error) {
	rows, err := tx.LiveRecipes(ctx)
	if err != nil {
		return nil, err
	}
	ingredients, err := tx.IngredientsOfLiveRecipes(ctx)
	if err != nil {
		return nil, err
	}
	index := make(map[int64]int, len(rows))
	out := make([]Live, len(rows))
	for i, r := range rows {
		out[i] = Live{Recipe: r}
		index[r.ID] = i
	}
	for _, ing := range ingredients {
		if i, ok := index[ing.RecipeID]; ok {
			out[i].Ingredients = append(out[i].Ingredients, ing)
		}
	}
	return out, nil
}

// Filter is filter_recipes: `search` in the title, a tag or an ingredient; `tag` one of the tags (both ignore case and
// accents); `category` one of the categories, or "none" for recipes without any.
func Filter(recipes []Live, search, tag, category string) []Live {
	if pytext.Strip(search) != "" {
		needle := pytext.SortKey(pytext.Strip(search))
		var kept []Live
		for _, r := range recipes {
			if matches(r, needle) {
				kept = append(kept, r)
			}
		}
		recipes = kept
	}
	if pytext.Strip(tag) != "" {
		wanted := pytext.SortKey(pytext.Strip(tag))
		var kept []Live
		for _, r := range recipes {
			for _, t := range r.Tags.V {
				if pytext.SortKey(t) == wanted {
					kept = append(kept, r)
					break
				}
			}
		}
		recipes = kept
	}
	switch category {
	case "":
	case "none":
		var kept []Live
		for _, r := range recipes {
			if len(categories.Clean(r.Categories.V)) == 0 {
				kept = append(kept, r)
			}
		}
		recipes = kept
	default:
		var kept []Live
		for _, r := range recipes {
			for _, c := range r.Categories.V {
				if c == category {
					kept = append(kept, r)
					break
				}
			}
		}
		recipes = kept
	}
	return recipes
}

func matches(r Live, needle string) bool {
	if strings.Contains(pytext.SortKey(r.Title), needle) {
		return true
	}
	for _, t := range r.Tags.V {
		if strings.Contains(pytext.SortKey(t), needle) {
			return true
		}
	}
	for _, i := range r.Ingredients {
		if strings.Contains(pytext.SortKey(i.Name), needle) {
			return true
		}
	}
	return false
}

// SortByTitle sorts recipes by their title without case and accents (stable).
func SortByTitle(recipes []Live) {
	keys := make(map[int64]string, len(recipes))
	for _, r := range recipes {
		keys[r.ID] = pytext.SortKey(r.Title)
	}
	sort.SliceStable(recipes, func(i, j int) bool { return keys[recipes[i].ID] < keys[recipes[j].ID] })
}

// NormalizeTags is normalize_tags: tags without blanks and duplicates; a tag the family already uses in another case
// keeps that spelling ("vegi" becomes "Vegi"), so the tag filter lists it once.
func NormalizeTags(ctx context.Context, tx *q.Queries, tags []string, exceptID int64) ([]string, error) {
	live, err := tx.LiveRecipes(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]string{}
	for _, r := range live {
		if r.ID == exceptID {
			continue
		}
		for _, tag := range r.Tags.V {
			if _, ok := known[pytext.Casefold(tag)]; !ok {
				known[pytext.Casefold(tag)] = tag
			}
		}
	}
	result := []string{}
	seen := map[string]bool{}
	for _, raw := range tags {
		tag := pytext.Strip(raw)
		key := pytext.Casefold(tag)
		if tag != "" && !seen[key] {
			seen[key] = true
			if spelled, ok := known[key]; ok {
				tag = spelled
			}
			result = append(result, tag)
		}
	}
	return result, nil
}

// Today is the family's today as the database holds a date: what counts as eaten (timeutil.today).
func Today(now time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.UTC
	}
	return now.In(zone).Format("2006-01-02")
}
