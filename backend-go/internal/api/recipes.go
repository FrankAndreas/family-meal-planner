package api

// The recipes (recipes_api.py): the collection, one recipe, its ratings and favourites, and its photo. The rules are in
// packages recipes, scaling, categories and photos.

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/memtrim"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/scaling"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/settings"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/units"
)

// maxJSONBody is how large a recipe may be to send: nginx's client_max_body_size (26m) is all Python had.
const maxJSONBody = 26 << 20

// ErrPhotoLink is what a PhotoFetcher answers for a link that gave no picture: refused, unreachable, or a page without
// one. The answer is 400 photo_link_failed.
var ErrPhotoLink = errors.New("photo link failed")

// PhotoFetcher reads the picture a link shows: a picture's own address, or a page's, and then the picture it shows when
// shared. Only public web servers (fetch). Its errors are ErrPhotoLink, or others for a failure of the app. Never
// called inside a transaction.
type PhotoFetcher interface {
	PhotoFromLink(ctx context.Context, link string) ([]byte, error)
}

// IngredientIn is schemas.IngredientIn.
type IngredientIn struct {
	Group  *string  `json:"group,omitempty" nullable:"true"`
	Amount *float64 `json:"amount,omitempty" nullable:"true" exclusiveMinimum:"0"`
	Unit   *string  `json:"unit,omitempty" nullable:"true"`
	Name   string   `json:"name"`
	Note   string   `json:"note,omitempty"`
}

// RecipeIn is schemas.RecipeIn. Texts that Python strips before it counts their length are checked by validate.
type RecipeIn struct {
	Title        string         `json:"title"`
	Servings     float64        `json:"servings" exclusiveMinimum:"0" maximum:"100"`
	ServingsUnit *string        `json:"servings_unit,omitempty" nullable:"true"`
	PrepMinutes  *int64         `json:"prep_minutes,omitempty" nullable:"true" minimum:"0" maximum:"1440"`
	CookMinutes  *int64         `json:"cook_minutes,omitempty" nullable:"true" minimum:"0" maximum:"1440"`
	Ingredients  []IngredientIn `json:"ingredients,omitempty" maxItems:"200"`
	Steps        []string       `json:"steps,omitempty" maxItems:"100"`
	Tags         []string       `json:"tags,omitempty" maxItems:"20"`
	Categories   []string       `json:"categories,omitempty" maxItems:"20" enum:"breakfast,apero,starter,soup,salad,main,side,dessert,baking,snack"`
	Notes        string         `json:"notes,omitempty" maxLength:"10000"`
	SourceKind   string         `json:"source_kind,omitempty" enum:"manual,url,mail,scan,text" default:"manual"`
	SourceURL    *string        `json:"source_url,omitempty" nullable:"true"`
	Language     *string        `json:"language,omitempty" nullable:"true" enum:"de,en"`
	// Saving a draft from the inbox: the item it came from (its photo is taken over, the item is done)
	InboxItemID *int64 `json:"inbox_item_id,omitempty" nullable:"true"`
}

// IngredientOut is schemas.IngredientOut.
type IngredientOut struct {
	ID     int64    `json:"id"`
	Group  *string  `json:"group" nullable:"true"`
	Amount *float64 `json:"amount" nullable:"true"`
	Unit   *string  `json:"unit" nullable:"true"`
	Name   string   `json:"name"`
	Note   string   `json:"note"`
	// The amount for `people` (rounded), the same as amount at the recipe's own yield
	ScaledAmount *float64 `json:"scaled_amount" nullable:"true"`
}

// RatingOut is schemas.RatingOut.
type RatingOut struct {
	UserID int64  `json:"user_id"`
	Name   string `json:"name"`
	Stars  int64  `json:"stars"`
}

// SourceMail is the mail or pasted link a recipe was saved from: who sent it, and when.
type SourceMail struct {
	ID         int64   `json:"id"`
	Kind       string  `json:"kind" enum:"mail,url,scan,text"`
	UserName   *string `json:"user_name" nullable:"true"`
	ReceivedAt string  `json:"received_at" format:"date-time"`
}

// OriginalIngredient is schemas.OriginalIngredient.
type OriginalIngredient struct {
	Name string `json:"name"`
	Note string `json:"note"`
}

// Original is a recipe's text before an AI translation (amounts and units never change in one).
type Original struct {
	Title       string               `json:"title"`
	Ingredients []OriginalIngredient `json:"ingredients"`
	Steps       []string             `json:"steps"`
	Notes       string               `json:"notes"`
	Tags        []string             `json:"tags"`
	Language    *string              `json:"language" nullable:"true" enum:"de,en" required:"false"`
}

// RecipeOut is schemas.RecipeOut.
type RecipeOut struct {
	recipes.Summary
	PrepMinutes   *int64          `json:"prep_minutes" nullable:"true"`
	CookMinutes   *int64          `json:"cook_minutes" nullable:"true"`
	Steps         []string        `json:"steps"`
	Notes         string          `json:"notes"`
	SourceKind    string          `json:"source_kind" enum:"manual,url,mail,scan,text"`
	SourceURL     *string         `json:"source_url" nullable:"true"`
	Language      *string         `json:"language" nullable:"true" enum:"de,en"`
	CreatedByName *string         `json:"created_by_name" nullable:"true"`
	Deleted       bool            `json:"deleted"`
	Ingredients   []IngredientOut `json:"ingredients"`
	Ratings       []RatingOut     `json:"ratings"`
	People        *float64        `json:"people" nullable:"true"`
	Factor        float64         `json:"factor"`
	InboxItemID   *int64          `json:"inbox_item_id" nullable:"true"`
	SourceMail    *SourceMail     `json:"source_mail"`
	Original      *Original       `json:"original"`
	// Not in the family's language (or unknown, from outside): into which a parent can have it translated
	TranslateInto *string `json:"translate_into" nullable:"true" enum:"de,en"`
}

// TagCount is schemas.TagCount.
type TagCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// RatingIn is schemas.RatingIn.
type RatingIn struct {
	Stars *int64 `json:"stars" nullable:"true" minimum:"1" maximum:"5"`
}

// FavoriteIn is schemas.FavoriteIn.
type FavoriteIn struct {
	Favorite bool `json:"favorite"`
}

// UrlIn is schemas.UrlIn: a web link, stripped.
type UrlIn struct {
	URL string `json:"url"`
}

type recipePath struct {
	RecipeID int64 `path:"recipe_id"`
}

type recipeOutput struct{ Body RecipeOut }

// invalid is a 422 with the entries FastAPI lists: the value sent is never in them.
type invalid []apierr.ValidationItem

func (v *invalid) add(kind string, msg string, loc ...any) {
	*v = append(*v, apierr.ValidationItem{Type: kind, Loc: append([]any{"body"}, loc...), Msg: msg})
}

func (v *invalid) valueError(msg string, loc ...any) {
	v.add("value_error", "Value error, "+msg, loc...)
}

// length checks a text's length in characters, as StringConstraints does.
func (v *invalid) length(text string, min, max int, loc ...any) {
	switch n := pytext.Len(text); {
	case n < min:
		word := "characters"
		if min == 1 {
			word = "character"
		}
		v.add("string_too_short", "String should have at least "+strconv.Itoa(min)+" "+word, loc...)
	case n > max:
		v.add("string_too_long", "String should have at most "+strconv.Itoa(max)+" characters", loc...)
	}
}

func (v invalid) err() error {
	if len(v) == 0 {
		return nil
	}
	return &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem(v)}
}

// otherAddress is OTHER_ADDRESS: "scheme:rest" without spaces, an address and not a text. \S is Python's: no
// whitespace of Unicode.
func otherAddress(s string) bool {
	scheme, rest, ok := strings.Cut(s, ":")
	if !ok || scheme == "" || !isLetter(scheme[0]) {
		return false
	}
	for i := 1; i < len(scheme); i++ {
		if c := scheme[i]; !isLetter(c) && !(c >= '0' && c <= '9') && c != '+' && c != '.' && c != '-' {
			return false
		}
	}
	return strings.IndexFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }) < 0
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// recipeData is a RecipeIn after its validators: stripped, cleaned, and what is none as None.
type recipeData struct {
	title        string
	servings     float64
	servingsUnit sql.NullString
	prep, cook   sql.NullInt64
	ingredients  []q.InsertIngredientParams
	steps        []string
	tags         []string
	categories   []string
	notes        string
	sourceKind   string
	sourceURL    sql.NullString
	language     sql.NullString
}

// validate is what pydantic's RecipeIn does beyond the schema: strips, the lengths after stripping, the units, the
// source, the cleaned steps and categories.
func validate(in RecipeIn) (recipeData, error) {
	var bad invalid
	d := recipeData{
		title: pytext.Strip(in.Title), servings: in.Servings, notes: in.Notes, sourceKind: in.SourceKind,
		steps: []string{}, categories: categories.Clean(in.Categories), tags: in.Tags,
	}
	if d.sourceKind == "" {
		d.sourceKind = "manual"
	}
	bad.length(d.title, 1, 200, "title")
	if in.ServingsUnit != nil {
		unit := pytext.Strip(*in.ServingsUnit)
		bad.length(unit, 0, 30, "servings_unit")
		// A yield "unit" that just says people: such a recipe scales by its own servings, not by the family size
		if unit != "" && !recipes.PeopleUnit(unit) {
			d.servingsUnit = sql.NullString{String: unit, Valid: true}
		}
	}
	if in.PrepMinutes != nil {
		d.prep = sql.NullInt64{Int64: *in.PrepMinutes, Valid: true}
	}
	if in.CookMinutes != nil {
		d.cook = sql.NullInt64{Int64: *in.CookMinutes, Valid: true}
	}
	for n, i := range in.Ingredients {
		row := q.InsertIngredientParams{Position: int64(n), Name: pytext.Strip(i.Name), Note: pytext.Strip(i.Note)}
		if i.Group != nil {
			group := pytext.Strip(*i.Group)
			bad.length(group, 0, 100, "ingredients", n, "group")
			// A blank group is none
			row.Group = sql.NullString{String: group, Valid: group != ""}
		}
		if i.Amount != nil {
			row.Amount = sql.NullFloat64{Float64: *i.Amount, Valid: true}
		}
		if i.Unit != nil {
			if !units.Known(*i.Unit) {
				bad.valueError("unknown_unit", "ingredients", n, "unit")
			}
			row.Unit = sql.NullString{String: *i.Unit, Valid: true}
		}
		bad.length(row.Name, 1, 200, "ingredients", n, "name")
		bad.length(row.Note, 0, 200, "ingredients", n, "note")
		d.ingredients = append(d.ingredients, row)
	}
	for _, step := range in.Steps {
		if step = pytext.Strip(step); step != "" {
			d.steps = append(d.steps, step)
		}
	}
	for n, tag := range in.Tags {
		bad.length(tag, 0, 40, "tags", n)
	}
	if in.SourceURL != nil {
		link := pytext.Strip(*in.SourceURL)
		bad.length(link, 0, 1000, "source_url")
		// A web link (shown as a link) or a text like "Betty Bossi, S. 42" (shown as text); never an address like
		// javascript: or file: from an import
		lower := strings.ToLower(link)
		if link != "" && otherAddress(link) && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			bad.valueError("not_a_web_link", "source_url")
		}
		d.sourceURL = sql.NullString{String: link, Valid: link != ""}
	}
	if in.Language != nil {
		d.language = sql.NullString{String: *in.Language, Valid: true}
	}
	return d, bad.err()
}

// webLink is web_link of the schemas: http or https, a host, and port 80 or 443 if any.
func webLink(link string) bool {
	u, err := url.Parse(link)
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.Hostname() == "" {
		return false
	}
	port := u.Port()
	return port == "" || port == "80" || port == "443"
}

// validateURL is UrlIn: stripped, 1 to 1000 characters, a web link.
func validateURL(in UrlIn) (string, error) {
	var bad invalid
	link := pytext.Strip(in.URL)
	bad.length(link, 1, 1000, "url")
	if len(bad) == 0 && !webLink(link) {
		bad.valueError("not_a_web_link", "url")
	}
	return link, bad.err()
}

// isoformat is a naive datetime as Python writes it: without the fraction when it is zero.
func isoformat(t time.Time) string {
	if t.Nanosecond()/1000 == 0 {
		return t.UTC().Format("2006-01-02T15:04:05")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000")
}

func (s *server) today() string { return recipes.Today(s.Now(), s.Settings.Location) }

// recipeOut is recipe_out: the recipe as person `me` sees it, scaled for `people` if given.
func (s *server) recipeOut(ctx context.Context, tx *q.Queries, r q.Recipe, me int64, people *float64) (RecipeOut, error) {
	factor := 1.0
	if people != nil {
		set, err := settings.Get(ctx, tx)
		if err != nil {
			return RecipeOut{}, err
		}
		factor = scaling.Factor(r.Servings, r.ServingsUnit.Valid, *people, set.FamilySize)
	}
	votes, err := recipes.LoadVotes(ctx, tx, []int64{r.ID}, s.today())
	if err != nil {
		return RecipeOut{}, err
	}
	rows, err := tx.IngredientsOfRecipe(ctx, r.ID)
	if err != nil {
		return RecipeOut{}, err
	}
	out := RecipeOut{
		Summary: votes.Summary(r, me), Steps: r.Steps.V, Notes: r.Notes, SourceKind: r.SourceKind,
		Deleted: r.DeletedAt.Valid, People: people, Factor: factor,
		Ingredients: make([]IngredientOut, 0, len(rows)), Ratings: []RatingOut{},
	}
	if r.PrepMinutes.Valid {
		out.PrepMinutes = &r.PrepMinutes.Int64
	}
	if r.CookMinutes.Valid {
		out.CookMinutes = &r.CookMinutes.Int64
	}
	if r.SourceUrl.Valid {
		out.SourceURL = &r.SourceUrl.String
	}
	if r.Language.Valid {
		out.Language = &r.Language.String
	}
	if r.CreatedBy.Valid {
		creator, err := tx.UserByID(ctx, r.CreatedBy.Int64)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return RecipeOut{}, err
		}
		if err == nil {
			out.CreatedByName = &creator.Name
		}
	}
	for _, i := range rows {
		item := IngredientOut{ID: i.ID, Name: i.Name, Note: i.Note}
		var amount *float64
		if i.Amount.Valid {
			amount = &i.Amount.Float64
			item.Amount = amount
		}
		if i.Group.Valid {
			item.Group = &i.Group.String
		}
		if i.Unit.Valid {
			item.Unit = &i.Unit.String
		}
		item.ScaledAmount = scaling.Scale(amount, i.Unit.String, factor)
		out.Ingredients = append(out.Ingredients, item)
	}
	for _, rating := range votes.Ratings[r.ID] {
		out.Ratings = append(out.Ratings, RatingOut{UserID: rating.UserID, Name: rating.Name, Stars: rating.Stars})
	}
	item, err := tx.InboxItemOfRecipe(ctx, sql.NullInt64{Int64: r.ID, Valid: true})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RecipeOut{}, err
	}
	if err == nil {
		out.InboxItemID = &item.ID
		out.SourceMail = &SourceMail{ID: item.ID, Kind: item.Kind, ReceivedAt: isoformat(item.ReceivedAt.Time)}
		if item.UserName.Valid {
			out.SourceMail.UserName = &item.UserName.String
		}
	}
	if r.Original.Valid {
		out.Original = originalOf(r.Original.String)
	}
	// Not in the family's language (or unknown, from outside): into which a parent can have it translated
	target := s.Settings.DefaultLanguage
	if !(r.Language.Valid && r.Language.String == target || !r.Language.Valid && r.SourceKind == "manual") {
		out.TranslateInto = &target
	}
	return out, nil
}

// originalOf reads a stored original as the schema does: what is missing is empty.
func originalOf(text string) *Original {
	// JSON null is what SQLAlchemy stores for none
	if text == "null" {
		return nil
	}
	var stored struct {
		Title       string `json:"title"`
		Ingredients []struct {
			Name string `json:"name"`
			Note string `json:"note"`
		} `json:"ingredients"`
		Steps    []string `json:"steps"`
		Notes    string   `json:"notes"`
		Tags     []string `json:"tags"`
		Language *string  `json:"language"`
	}
	if err := decodeJSON(text, &stored); err != nil {
		return nil
	}
	out := &Original{Title: stored.Title, Steps: stored.Steps, Notes: stored.Notes, Tags: stored.Tags, Language: stored.Language}
	out.Ingredients = make([]OriginalIngredient, 0, len(stored.Ingredients))
	for _, i := range stored.Ingredients {
		out.Ingredients = append(out.Ingredients, OriginalIngredient{Name: i.Name, Note: i.Note})
	}
	return out
}

// answer is the recipe as person `me` sees it, after a change: read when it is committed.
func (s *server) answer(ctx context.Context, id, me int64) (*recipeOutput, error) {
	tx := q.New(s.DB)
	r, err := tx.RecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	out, err := s.recipeOut(ctx, tx, r, me, nil)
	return &recipeOutput{out}, err
}

// ingredientsOf inserts a recipe's ingredients.
func insertIngredients(ctx context.Context, tx *q.Queries, id int64, rows []q.InsertIngredientParams) error {
	for _, row := range rows {
		row.RecipeID = id
		if _, err := tx.InsertIngredient(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func sameStrings(a, b []string) bool {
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

// listQuery is the query of GET /api/recipes.
type listQuery struct {
	Q         string `query:"q"`
	Tag       string `query:"tag"`
	Category  string `query:"category" doc:"One of the categories, none, or empty"`
	Favorites string `query:"favorites" doc:"mine, any, or empty"`
}

type readQuery struct {
	RecipeID int64 `path:"recipe_id"`
	// 0: not sent (0 itself is refused)
	People float64 `query:"people" exclusiveMinimum:"0" maximum:"100"`
}

type photoQuery struct {
	Name string `path:"name"`
	Size string `query:"size" enum:"full,card" default:"full"`
}

func queryError(name, pattern string) error {
	return &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{{
		Type: "string_pattern_mismatch", Loc: []any{"query", name}, Msg: "String should match pattern '" + pattern + "'",
	}}}
}

// finiteQuery refuses what a float parameter can be besides a number: NaN and ±Inf pass the schema's limits (every
// comparison with NaN is false) but are no JSON; Python's 422 for a value out of range.
func finiteQuery(name string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{{
			Type: "greater_than", Loc: []any{"query", name}, Msg: "Input should be a finite number",
		}}}
	}
	return nil
}

func (s *server) registerRecipes() {
	tags := []string{"recipes"}

	loggedIn(s, huma.Operation{
		OperationID: "list_recipes", Method: http.MethodGet, Path: "/api/recipes", Tags: tags, Summary: "List Recipes",
	}, func(ctx context.Context, in *listQuery) (*struct{ Body []recipes.Summary }, error) {
		if !(in.Category == "" || in.Category == "none" || categories.Known(in.Category)) {
			return nil, queryError("category", "^(|none|"+strings.Join(categories.All, "|")+")$")
		}
		if in.Favorites != "" && in.Favorites != "mine" && in.Favorites != "any" {
			return nil, queryError("favorites", "^(|mine|any)$")
		}
		me := auth.FromContext(ctx).ID
		tx := q.New(s.DB)
		live, err := recipes.LiveRecipes(ctx, tx)
		if err != nil {
			return nil, err
		}
		live = recipes.Filter(live, in.Q, in.Tag, in.Category)
		ids := make([]int64, len(live))
		for i, r := range live {
			ids[i] = r.ID
		}
		votes, err := recipes.LoadVotes(ctx, tx, ids, s.today())
		if err != nil {
			return nil, err
		}
		if in.Favorites != "" {
			var kept []recipes.Live
			for _, r := range live {
				if in.Favorites == "mine" && votes.Favorites[r.ID][me] || in.Favorites == "any" && len(votes.Favorites[r.ID]) > 0 {
					kept = append(kept, r)
				}
			}
			live = kept
		}
		recipes.SortByTitle(live)
		out := make([]recipes.Summary, 0, len(live))
		for _, r := range live {
			out = append(out, votes.Summary(r.Recipe, me))
		}
		return &struct{ Body []recipes.Summary }{out}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "create_recipe", Method: http.MethodPost, Path: "/api/recipes", Tags: tags, Summary: "Create Recipe",
		DefaultStatus: http.StatusCreated, MaxBodyBytes: maxJSONBody,
	}, func(ctx context.Context, in *struct{ Body RecipeIn }) (*recipeOutput, error) {
		data, err := validate(in.Body)
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		// A write finishes when the client hangs up
		ctx = context.WithoutCancel(ctx)
		if in.Body.InboxItemID != nil {
			return s.createFromInbox(ctx, data, *in.Body.InboxItemID)
		}
		var id int64
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			tagList, err := recipes.NormalizeTags(ctx, tx, data.tags, 0)
			if err != nil {
				return err
			}
			now := stored.Time{Time: s.Now()}
			id, err = tx.InsertRecipe(ctx, q.InsertRecipeParams{
				Title: data.title, Servings: data.servings, ServingsUnit: data.servingsUnit, PrepMinutes: data.prep,
				CookMinutes: data.cook, Steps: stored.StringList{V: data.steps}, Tags: stored.StringList{V: tagList},
				Categories: stored.AnyList{V: toAny(data.categories)}, Notes: data.notes, SourceKind: data.sourceKind,
				SourceUrl: data.sourceURL, Language: data.language, CreatedBy: sql.NullInt64{Int64: me, Valid: true},
				CreatedAt: now, UpdatedAt: now,
			})
			if err != nil {
				return err
			}
			return insertIngredients(ctx, tx, id, data.ingredients)
		})
		if err != nil {
			return nil, err
		}
		return s.answer(ctx, id, me)
	})

	loggedIn(s, huma.Operation{
		OperationID: "read_recipe", Method: http.MethodGet, Path: "/api/recipes/{recipe_id}", Tags: tags,
		Summary: "Read Recipe",
	}, func(ctx context.Context, in *readQuery) (*recipeOutput, error) {
		if err := finiteQuery("people", in.People); err != nil {
			return nil, err
		}
		tx := q.New(s.DB)
		r, err := recipes.Get(ctx, tx, in.RecipeID, true)
		if err != nil {
			return nil, apierr.Answer(err)
		}
		var people *float64
		if in.People != 0 {
			people = &in.People
		}
		out, err := s.recipeOut(ctx, tx, r, auth.FromContext(ctx).ID, people)
		return &recipeOutput{out}, err
	})

	loggedIn(s, huma.Operation{
		OperationID: "update_recipe", Method: http.MethodPut, Path: "/api/recipes/{recipe_id}", Tags: tags,
		Summary: "Update Recipe", MaxBodyBytes: maxJSONBody,
	}, func(ctx context.Context, in *struct {
		RecipeID int64 `path:"recipe_id"`
		Body     RecipeIn
	}) (*recipeOutput, error) {
		data, err := validate(in.Body)
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		ctx = context.WithoutCancel(ctx)
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			r, err := recipes.Get(ctx, tx, in.RecipeID, false)
			if err != nil {
				return apierr.Answer(err)
			}
			tagList, err := recipes.NormalizeTags(ctx, tx, data.tags, r.ID)
			if err != nil {
				return err
			}
			// The old rows go after the new are in, as SQLAlchemy flushes: the new rows' ids follow the old
			old, err := tx.IngredientsOfRecipe(ctx, r.ID)
			if err != nil {
				return err
			}
			if err := insertIngredients(ctx, tx, r.ID, data.ingredients); err != nil {
				return err
			}
			for _, o := range old {
				if err := tx.DeleteIngredient(ctx, o.ID); err != nil {
					return err
				}
			}
			// updated_at moves only when a column of the recipe changed (SQLAlchemy's onupdate)
			categoriesNow := categories.Clean(data.categories)
			unchanged := r.Title == data.title && r.Servings == data.servings && r.ServingsUnit == data.servingsUnit &&
				r.PrepMinutes == data.prep && r.CookMinutes == data.cook && sameStrings(r.Steps.V, data.steps) &&
				sameStrings(r.Tags.V, tagList) && sameStrings(categories.Clean(r.Categories.V), categoriesNow) &&
				len(r.Categories.V) == len(categoriesNow) && r.Notes == data.notes && r.SourceKind == data.sourceKind &&
				r.SourceUrl == data.sourceURL && r.Language == data.language
			if unchanged {
				return nil
			}
			return tx.UpdateRecipe(ctx, q.UpdateRecipeParams{
				Title: data.title, Servings: data.servings, ServingsUnit: data.servingsUnit, PrepMinutes: data.prep,
				CookMinutes: data.cook, Steps: stored.StringList{V: data.steps}, Tags: stored.StringList{V: tagList},
				Categories: stored.AnyList{V: toAny(categoriesNow)}, Notes: data.notes, SourceKind: data.sourceKind,
				SourceUrl: data.sourceURL, Language: data.language, UpdatedAt: stored.Time{Time: s.Now()}, ID: r.ID,
			})
		})
		if err != nil {
			return nil, err
		}
		return s.answer(ctx, in.RecipeID, me)
	})

	parentOnly(s, huma.Operation{
		OperationID: "delete_recipe", Method: http.MethodDelete, Path: "/api/recipes/{recipe_id}", Tags: tags,
		Summary: "Delete Recipe", DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *recipePath) (*struct{}, error) {
		ctx = context.WithoutCancel(ctx)
		return &struct{}{}, db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			r, err := recipes.Get(ctx, tx, in.RecipeID, false)
			if err != nil {
				return apierr.Answer(err)
			}
			now := stored.Time{Time: s.Now()}
			return tx.DeleteRecipeSoftly(ctx, q.DeleteRecipeSoftlyParams{
				DeletedAt: stored.NullTime{V: now, Valid: true}, UpdatedAt: now, ID: r.ID,
			})
		})
	})

	loggedIn(s, huma.Operation{
		OperationID: "list_tags", Method: http.MethodGet, Path: "/api/tags", Tags: tags, Summary: "List Tags",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []TagCount }, error) {
		live, err := recipes.LiveRecipes(ctx, q.New(s.DB))
		if err != nil {
			return nil, err
		}
		// In the order they were first seen; the sort keeps it for tags that sort the same
		counts := map[string]int64{}
		var names []string
		for _, r := range live {
			for _, tag := range r.Tags.V {
				if _, seen := counts[tag]; !seen {
					names = append(names, tag)
				}
				counts[tag]++
			}
		}
		keys := make(map[string]string, len(names))
		for _, n := range names {
			keys[n] = pytext.SortKey(n)
		}
		sortStable(names, func(a, b string) bool { return keys[a] < keys[b] })
		out := make([]TagCount, 0, len(names))
		for _, n := range names {
			out = append(out, TagCount{Name: n, Count: counts[n]})
		}
		return &struct{ Body []TagCount }{out}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "list_units", Method: http.MethodGet, Path: "/api/units", Tags: tags, Summary: "List Units",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []string }, error) {
		return &struct{ Body []string }{units.All}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "rate_recipe", Method: http.MethodPut, Path: "/api/recipes/{recipe_id}/rating", Tags: tags,
		Summary: "Rate Recipe",
	}, func(ctx context.Context, in *struct {
		RecipeID int64 `path:"recipe_id"`
		Body     RatingIn
	}) (*recipeOutput, error) {
		me := auth.FromContext(ctx).ID
		ctx = context.WithoutCancel(ctx)
		err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			r, err := recipes.Get(ctx, tx, in.RecipeID, false)
			if err != nil {
				return apierr.Answer(err)
			}
			rating, err := tx.GetRating(ctx, q.GetRatingParams{RecipeID: r.ID, UserID: me})
			found := err == nil
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			switch {
			case in.Body.Stars == nil:
				if found {
					return tx.DeleteRating(ctx, q.DeleteRatingParams{RecipeID: r.ID, UserID: me})
				}
			case !found:
				return tx.InsertRating(ctx, q.InsertRatingParams{
					RecipeID: r.ID, UserID: me, Stars: *in.Body.Stars, UpdatedAt: stored.Time{Time: s.Now()},
				})
			case rating.Stars != *in.Body.Stars:
				return tx.UpdateRating(ctx, q.UpdateRatingParams{
					Stars: *in.Body.Stars, UpdatedAt: stored.Time{Time: s.Now()}, RecipeID: r.ID, UserID: me,
				})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return s.answer(ctx, in.RecipeID, me)
	})

	loggedIn(s, huma.Operation{
		OperationID: "favorite_recipe", Method: http.MethodPut, Path: "/api/recipes/{recipe_id}/favorite", Tags: tags,
		Summary: "Favorite Recipe",
	}, func(ctx context.Context, in *struct {
		RecipeID int64 `path:"recipe_id"`
		Body     FavoriteIn
	}) (*recipeOutput, error) {
		me := auth.FromContext(ctx).ID
		ctx = context.WithoutCancel(ctx)
		err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			r, err := recipes.Get(ctx, tx, in.RecipeID, false)
			if err != nil {
				return apierr.Answer(err)
			}
			_, err = tx.GetFavorite(ctx, q.GetFavoriteParams{RecipeID: r.ID, UserID: me})
			found := err == nil
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			switch {
			case in.Body.Favorite && !found:
				return tx.InsertFavorite(ctx, q.InsertFavoriteParams{
					RecipeID: r.ID, UserID: me, CreatedAt: stored.Time{Time: s.Now()},
				})
			case !in.Body.Favorite && found:
				return tx.DeleteFavorite(ctx, q.DeleteFavoriteParams{RecipeID: r.ID, UserID: me})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return s.answer(ctx, in.RecipeID, me)
	})

	parentOnly(s, huma.Operation{
		OperationID: "translate_recipe", Method: http.MethodPost, Path: "/api/recipes/{recipe_id}/translate", Tags: tags,
		Summary:     "Translate Recipe",
		Description: "The recipe in the family's language (DEFAULT_LANGUAGE), by the AI; amounts and units stay, the text before is kept as the original.",
	}, func(ctx context.Context, in *recipePath) (*recipeOutput, error) {
		me := auth.FromContext(ctx).ID
		// A write finishes when the client hangs up
		ctx = context.WithoutCancel(ctx)
		tx := q.New(s.DB)
		r, err := recipes.Get(ctx, tx, in.RecipeID, false)
		if err != nil {
			return nil, apierr.Answer(err)
		}
		target := s.Settings.DefaultLanguage
		if r.Language.Valid && r.Language.String == target {
			return nil, apierr.New(http.StatusBadRequest, "already_translated", nil)
		}
		rows, err := tx.IngredientsOfRecipe(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		text := ai.Text{Title: r.Title, Steps: r.Steps.V, Notes: r.Notes, Tags: r.Tags.V}
		for _, i := range rows {
			text.Ingredients = append(text.Ingredients, ai.NameNote{Name: i.Name, Note: i.Note})
		}
		call, err := s.takeCall(ctx, "translate", nil, &r.ID)
		if err != nil {
			return nil, err
		}
		translated, err := s.AI.Translate(ctx, text, target)
		if errors.Is(err, ai.ErrFailed) {
			return nil, apierr.New(http.StatusBadGateway, "ai_failed", nil)
		} else if err != nil {
			return nil, err
		}
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			if err := ai.SetTokens(ctx, tx, call, translated.Tokens); err != nil {
				return err
			}
			// Read again: what was changed while the AI was thinking is what is translated over
			r, err := recipes.Get(ctx, tx, in.RecipeID, true)
			if err != nil {
				return apierr.Answer(err)
			}
			rows, err := tx.IngredientsOfRecipe(ctx, r.ID)
			if err != nil {
				return err
			}
			// A second translation (after edits) keeps the very first original
			original := r.Original
			if !original.Valid || original.String == "null" {
				text, err := stored.Dumps(struct {
					ai.Text
					Language *string `json:"language"`
				}{text, nullString(r.Language)})
				if err != nil {
					return err
				}
				original = sql.NullString{String: text, Valid: true}
			}
			// In the spelling the family already uses for a tag ("vegi" becomes "Vegi")
			tagList, err := recipes.NormalizeTags(ctx, tx, translated.Text.Tags, r.ID)
			if err != nil {
				return err
			}
			err = tx.SetRecipeTranslation(ctx, q.SetRecipeTranslationParams{
				Title: translated.Text.Title, Steps: stored.StringList{V: translated.Text.Steps}, Notes: translated.Text.Notes,
				Language: sql.NullString{String: target, Valid: true}, Tags: stored.StringList{V: tagList},
				Original: original, UpdatedAt: stored.Time{Time: s.Now()}, ID: r.ID,
			})
			if err != nil {
				return err
			}
			for i, ingredient := range rows[:min(len(rows), len(translated.Text.Ingredients))] {
				err := tx.SetIngredientText(ctx, q.SetIngredientTextParams{
					Name: translated.Text.Ingredients[i].Name, Note: translated.Text.Ingredients[i].Note, ID: ingredient.ID,
				})
				if err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return s.answer(ctx, in.RecipeID, me)
	})

	s.registerPhotos(tags)
}

func nullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}

// uploadForm is the form of POST /api/recipes/{id}/photo, for the document: the request is read by the handler itself.
type uploadForm struct {
	File string `json:"file" format:"binary"`
}

// photoUpload is what the form had.
type photoUpload struct {
	data   []byte
	tooBig bool
}

// maxForm bounds an upload's whole form, as nginx's client_max_body_size in front does (26m).
const maxForm = photos.MaxBytes + 1024*1024

// readUpload reads the form's file as it streams in; only one byte past the limit is kept of one that is too big.
func readUpload(r *http.Request) (photoUpload, error) {
	missing := &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{
		{Type: "missing", Loc: []any{"body", "file"}, Msg: "Field required"},
	}}
	body := http.MaxBytesReader(nil, r.Body, maxForm)
	r.Body = body
	// Also after a refusal the rest is read, for a client that sends its whole request before it looks at the answer
	defer io.Copy(io.Discard, body)
	reader, err := r.MultipartReader()
	if err != nil {
		return photoUpload{}, missing
	}
	var u photoUpload
	found := false
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return u, formError(err)
		}
		if part.FormName() == "file" && part.FileName() != "" {
			data, err := io.ReadAll(io.LimitReader(part, photos.MaxBytes+1))
			if err != nil {
				return u, formError(err)
			}
			u.data, u.tooBig, found = data, len(data) > photos.MaxBytes, true
		}
	}
	if !found {
		return u, missing
	}
	return u, nil
}

// formError is a form that can't be read: past the limit of the whole form the photo is too large; otherwise a 400.
func formError(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return apierr.New(http.StatusRequestEntityTooLarge, "photo_too_large", nil)
	}
	return apierr.New(http.StatusBadRequest, "There was an error parsing the body", nil)
}

// setPhoto gives the recipe the stored photo (name "" for none) and answers the photo it had.
func (s *server) setPhoto(ctx context.Context, id int64, name string) (old string, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		r, err := recipes.Get(ctx, tx, id, false)
		if err != nil {
			return apierr.Answer(err)
		}
		old = r.Photo.String
		if r.Photo.String == name && r.Photo.Valid == (name != "") {
			return nil
		}
		return tx.SetRecipePhoto(ctx, q.SetRecipePhotoParams{
			Photo: sql.NullString{String: name, Valid: name != ""}, UpdatedAt: stored.Time{Time: s.Now()}, ID: id,
		})
	})
	return old, err
}

// replacePhoto stores the picture, makes it the recipe's photo and removes the old one. The picture is decoded and
// written before the transaction, never inside it. ctx is the request's: a client that hangs up leaves the queue for the
// picture slot and lets go of its upload; only the writes after the picture is made finish without it.
func (s *server) replacePhoto(ctx context.Context, id, me int64, data []byte) (*recipeOutput, error) {
	folder := photos.In(s.Settings.DataDir)
	leave, err := photos.Enter()
	if err != nil {
		return nil, apierr.New(http.StatusServiceUnavailable, "busy", nil)
	}
	name, err := folder.Store(ctx, data)
	leave()
	if errors.Is(err, photos.ErrUnreadable) {
		return nil, apierr.New(http.StatusBadRequest, "photo_unreadable", nil)
	}
	if err != nil {
		return nil, err
	}
	// The picture's memory goes back soon, whatever happens next
	memtrim.Soon()
	// A write finishes when the client hangs up
	ctx = context.WithoutCancel(ctx)
	old, err := s.setPhoto(ctx, id, name)
	if err != nil {
		// No row, no file: nothing could ever serve or remove it
		folder.Delete(name)
		return nil, err
	}
	folder.Delete(old)
	return s.answer(ctx, id, me)
}

func (s *server) registerPhotos(tags []string) {
	doc := s.api.OpenAPI()
	loggedIn(s, huma.Operation{
		OperationID: "upload_photo", Method: http.MethodPost, Path: "/api/recipes/{recipe_id}/photo", Tags: tags,
		Summary: "Upload Photo",
	}, func(ctx context.Context, in *recipePath) (*recipeOutput, error) {
		// The form is read before the recipe is looked for, as FastAPI does
		u, err := readUpload(request(ctx))
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		if _, err := recipes.Get(ctx, q.New(s.DB), in.RecipeID, false); err != nil {
			return nil, apierr.Answer(err)
		}
		if u.tooBig {
			return nil, apierr.New(http.StatusRequestEntityTooLarge, "photo_too_large", nil)
		}
		return s.replacePhoto(ctx, in.RecipeID, me, u.data)
	})
	// Documented once registered: Huma would read a body it is given
	doc.Paths["/api/recipes/{recipe_id}/photo"].Post.RequestBody = &huma.RequestBody{
		Required: true, Content: map[string]*huma.MediaType{
			"multipart/form-data": {Schema: doc.Components.Schemas.Schema(reflectTypeOf[uploadForm](), true, "")},
		},
	}

	loggedIn(s, huma.Operation{
		OperationID: "photo_from_link", Method: http.MethodPost, Path: "/api/recipes/{recipe_id}/photo-url", Tags: tags,
		Summary: "Photo From Link",
		Description: "A picture's link, or a page's: then the picture it shows when shared. Only public web servers " +
			"(see fetch).",
	}, func(ctx context.Context, in *struct {
		RecipeID int64 `path:"recipe_id"`
		Body     UrlIn
	}) (*recipeOutput, error) {
		link, err := validateURL(in.Body)
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		if _, err := recipes.Get(ctx, q.New(s.DB), in.RecipeID, false); err != nil {
			return nil, apierr.Answer(err)
		}
		if s.PhotoFetcher == nil {
			return nil, apierr.New(http.StatusBadRequest, "photo_link_failed", nil)
		}
		data, err := s.PhotoFetcher.PhotoFromLink(ctx, link)
		if errors.Is(err, ErrPhotoLink) {
			return nil, apierr.New(http.StatusBadRequest, "photo_link_failed", nil)
		}
		if err != nil {
			return nil, err
		}
		return s.replacePhoto(ctx, in.RecipeID, me, data)
	})

	loggedIn(s, huma.Operation{
		OperationID: "remove_photo", Method: http.MethodDelete, Path: "/api/recipes/{recipe_id}/photo", Tags: tags,
		Summary: "Remove Photo",
	}, func(ctx context.Context, in *recipePath) (*recipeOutput, error) {
		me := auth.FromContext(ctx).ID
		ctx = context.WithoutCancel(ctx)
		old, err := s.setPhoto(ctx, in.RecipeID, "")
		if err != nil {
			return nil, err
		}
		photos.In(s.Settings.DataDir).Delete(old)
		return s.answer(ctx, in.RecipeID, me)
	})

	// Without login: <img> can't send the token. The names are random (unguessable); from outside Cloudflare Access
	// lets only the family through
	huma.Register(s.api, huma.Operation{
		OperationID: "read_photo", Method: http.MethodGet, Path: "/api/photos/{name}", Tags: tags, Summary: "Read Photo",
		Description: "`size=card`: the small version recipe cards show.",
		Responses: map[string]*huma.Response{"200": {
			Description: "The photo", Content: map[string]*huma.MediaType{"image/jpeg": {Schema: &huma.Schema{}}},
		}},
	}, func(ctx context.Context, in *photoQuery) (*huma.StreamResponse, error) {
		folder := photos.In(s.Settings.DataDir)
		var path string
		var found bool
		if in.Size == "card" {
			var err error
			if path, found, err = folder.Card(ctx, in.Name); err != nil {
				return nil, err
			}
		} else if p, ok := folder.Path(in.Name); ok {
			path, found = p, true
		}
		if !found {
			return nil, apierr.NotFound("photo_not_found")
		}
		return sendPhoto(path)
	})
}

// sendPhoto answers the file as Starlette's FileResponse does: the type, a year of caching, Last-Modified and ETag;
// a conditional request gets a 304, a range the part.
func sendPhoto(path string) (*huma.StreamResponse, error) {
	file, err := openRegular(path)
	if err != nil {
		return nil, apierr.NotFound("photo_not_found")
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		defer file.Close()
		r, w := unwrap(ctx)
		h := w.Header()
		h.Set("Content-Type", "image/jpeg")
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("Etag", photoETag(info))
		serveContent(w, r, info.ModTime(), file)
	}}, nil
}
