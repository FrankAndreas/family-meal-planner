package ai

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/units"
)

const (
	translateMarker  = "TRANSLATE:"
	categorizeMarker = "RECIPES:"
)

// Into is which language, said in the prompt's German.
var into = map[string]string{"de": "ins Deutsche (Schweizer Rechtschreibung: ss statt ß)", "en": "ins Englische"}

// Client is what the app asks of the AI. Every failure of the service, or an answer that isn't what was asked, is
// ErrFailed.
type Client interface {
	// Read is recipe_from_ai: a recipe from text and pictures.
	Read(ctx context.Context, text string, images [][]byte) (ReadResult, error)
	// Translate is translate: the recipe's text in the language lang ("de" or "en").
	Translate(ctx context.Context, text Text, lang string) (Translation, error)
	// Categorize is categorize: categories for recipes.
	Categorize(ctx context.Context, recipes []Recipe) (Categories, error)
}

// Service is the Client that asks a Completer.
type Service struct{ C Completer }

// NewClient is client_for: the fake with AI_FAKE=1, else the Infomaniak service. Whether the AI is on at all is
// TakeCall's to say.
func NewClient(c config.Settings) Client {
	if c.AIFake {
		return Service{C: Fake{}}
	}
	return Service{C: &Infomaniak{Settings: FromConfig(c)}}
}

// ReadResult is what recipe_from_ai answers: the draft, the raw answer (kept as part of the original), the tokens the
// service reported, and which of the given images were sent (positions): the AI's image_index counts only those.
type ReadResult struct {
	Draft recipes.Draft
	// ImageIndex is the AI's pick of the picture that shows the dish (nil: none)
	ImageIndex *int64
	// ServingsAreInt: Draft.Servings is the default 4, which Python holds as an int (4, not 4.0); every other value it
	// holds as a float. It matters where the draft is stored as JSON.
	ServingsAreInt bool
	Raw            string
	Tokens         *int64
	Sent           []int
}

// Text is the recipe's text as it is translated (the same shape comes back); the stored original has it too, with
// the language added.
type Text struct {
	Title       string     `json:"title"`
	Ingredients []NameNote `json:"ingredients"`
	Steps       []string   `json:"steps"`
	Notes       string     `json:"notes"`
	Tags        []string   `json:"tags"`
}

// NameNote is the text of an ingredient: its name and note.
type NameNote struct {
	Name string `json:"name"`
	Note string `json:"note"`
}

// Translation is the translated text, and the tokens the service reported.
type Translation struct {
	Text   Text
	Tokens *int64
}

// Recipe is what is sent of a recipe to be sorted: title, tags and ingredient names say enough; steps never go out.
type Recipe struct {
	ID          int64    `json:"id"`
	Title       string   `json:"title"`
	Tags        []string `json:"tags"`
	Ingredients []string `json:"ingredients"`
}

// Categories are the categories found, by recipe id (only for the ids asked, only known keys), and the tokens.
type Categories struct {
	Found  map[int64][]string
	Tokens *int64
}

func fill(prompt string, pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(prompt)
}

// imagePart is _image_part: a picture as the service takes it, as sharp as it sensibly takes (small text in screenshots
// must stay readable), or false for one that can't be read.
func imagePart(ctx context.Context, data []byte) (Part, bool) {
	jpeg, err := photos.Downscale(ctx, data, ImageSide, ImageQuality)
	if err != nil {
		return Part{}, false
	}
	return Part{ImageURL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg)}, true
}

// Read implements Client.
func (s Service) Read(ctx context.Context, text string, images [][]byte) (ReadResult, error) {
	prompt := fill(recipePrompt, "{units}", strings.Join(units.All, ", "), "{glosses}", categoryGlosses)
	content := []Part{{Text: prompt + pytext.Cut(text, MaxText)}}
	var sent []int
	for position, data := range images {
		if len(sent) >= MaxImages {
			break
		}
		if part, ok := imagePart(ctx, data); ok {
			content = append(content, part)
			sent = append(sent, position)
		}
	}
	answer, err := s.C.Complete(ctx, content)
	if err != nil {
		return ReadResult{}, err
	}
	result, err := ValidateDraft(answer.Text)
	if err != nil {
		return ReadResult{}, err
	}
	result.Raw, result.Tokens, result.Sent = answer.Text, answer.Tokens, sent
	return result, nil
}

// ValidateDraft is validate_draft: the answer as a draft, with everything cleaned and capped (it is untrusted).
func ValidateDraft(answer string) (ReadResult, error) {
	value, _, err := answerJSON(answer)
	if err != nil {
		return ReadResult{}, err
	}
	data, ok := value.(map[string]any)
	if !ok || str(data["title"], 200) == "" {
		return ReadResult{}, ErrFailed
	}
	ingredients := []recipes.Ingredient{}
	items := list(data["ingredients"])
	if len(items) > MaxIngredients {
		items = items[:MaxIngredients]
	}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok || str(item["name"], 200) == "" {
			continue
		}
		note := str(item["note"], 200)
		var unit *string
		if given := item["unit"]; given != nil {
			if u, isText := given.(string); isText && units.Known(u) {
				unit = &u
			} else {
				// A unit that isn't one of the list becomes part of the note
				var parts []string
				for _, p := range []string{str(given, 30), note} {
					if p != "" {
						parts = append(parts, p)
					}
				}
				note = pytext.Cut(strings.Join(parts, ", "), 200)
			}
		}
		ingredients = append(ingredients, recipes.Ingredient{
			Amount: number(item["amount"], 0, 100_000), Unit: unit, Name: str(item["name"], 200), Note: note,
		})
	}
	result := ReadResult{Draft: recipes.Draft{
		Title: str(data["title"], 200), Ingredients: ingredients, Notes: str(data["notes"], 2000),
		Steps: cleaned(list(data["steps"]), MaxSteps, 2000), Tags: cleaned(list(data["tags"]), 5, 40),
		Categories: categories.Clean(list(data["categories"])), Uncertain: cleaned(list(data["uncertain"]), 20, 200),
	}}
	if servings := number(data["servings"], 0, 100); servings != nil {
		result.Draft.Servings = *servings
	} else {
		result.Draft.Servings, result.ServingsAreInt = 4, true
	}
	if unit := str(data["servings_unit"], 30); unit != "" {
		result.Draft.ServingsUnit = &unit
	}
	result.Draft.PrepMinutes = minutes(data["prep_minutes"])
	result.Draft.CookMinutes = minutes(data["cook_minutes"])
	if n, ok := data["image_index"].(interface{ Int64() (int64, error) }); ok {
		if i, err := n.Int64(); err == nil {
			result.ImageIndex = &i
		}
	}
	if language, ok := data["language"].(string); ok && (language == "de" || language == "en") {
		result.Draft.Language = &language
	}
	return result, nil
}

func minutes(v any) *int64 {
	n := number(v, -1, 1440)
	if n == nil {
		return nil
	}
	i := int64(*n)
	return &i
}

// cleaned are the non-empty texts of the first `most` items, each cut to limit characters.
func cleaned(items []any, most, limit int) []string {
	if len(items) > most {
		items = items[:most]
	}
	out := []string{}
	for _, item := range items {
		if s := str(item, limit); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Translate implements Client. The tags that don't come back one for one stay as they were.
func (s Service) Translate(ctx context.Context, text Text, lang string) (Translation, error) {
	prompt := fill(translatePrompt, "{into}", into[lang])
	answer, err := s.C.Complete(ctx, []Part{{Text: prompt + translateMarker + dumps(text)}})
	if err != nil {
		return Translation{}, err
	}
	value, _, err := answerJSON(answer.Text)
	if err != nil {
		return Translation{}, err
	}
	data, ok := value.(map[string]any)
	if !ok {
		return Translation{}, ErrFailed
	}
	ingredients, okI := data["ingredients"].([]any)
	steps, okS := data["steps"].([]any)
	if str(data["title"], 200) == "" || !okI || len(ingredients) != len(text.Ingredients) || !okS || len(steps) != len(text.Steps) {
		return Translation{}, ErrFailed
	}
	out := Text{Title: str(data["title"], 200), Ingredients: make([]NameNote, len(ingredients)), Steps: make([]string, len(steps))}
	for i, old := range text.Ingredients {
		item, ok := ingredients[i].(map[string]any)
		if !ok {
			out.Ingredients[i] = old
			continue
		}
		name := str(item["name"], 200)
		if name == "" {
			name = old.Name
		}
		out.Ingredients[i] = NameNote{Name: name, Note: str(item["note"], 200)}
	}
	for i, old := range text.Steps {
		out.Steps[i] = str(steps[i], 2000)
		if out.Steps[i] == "" {
			out.Steps[i] = old
		}
	}
	if truthy(data["notes"]) {
		out.Notes = pytext.Cut(pyStr(data["notes"]), 10_000)
	}
	out.Tags = text.Tags
	if tags, ok := data["tags"].([]any); ok && len(tags) == len(text.Tags) {
		out.Tags = make([]string, len(tags))
		for i, old := range text.Tags {
			out.Tags[i] = str(tags[i], 40)
			if out.Tags[i] == "" {
				out.Tags[i] = old
			}
		}
	}
	return Translation{Text: out, Tokens: answer.Tokens}, nil
}

// Categorize implements Client. An answer about none of the recipes (another shape, other ids) failed: else the
// whole batch would count as tried.
func (s Service) Categorize(ctx context.Context, asked []Recipe) (Categories, error) {
	prompt := fill(categorizePrompt, "{glosses}", categoryGlosses)
	answer, err := s.C.Complete(ctx, []Part{{Text: prompt + categorizeMarker + dumps(asked)}})
	if err != nil {
		return Categories{}, err
	}
	_, text, err := answerJSON(answer.Text)
	if err != nil {
		return Categories{}, err
	}
	keys, values, ok := members(text)
	if !ok {
		return Categories{}, ErrFailed
	}
	ids := map[int64]bool{}
	for _, r := range asked {
		ids[r.ID] = true
	}
	found := map[int64][]string{}
	for i, key := range keys {
		if id, ok := pyInt(key); ok && ids[id] {
			found[id] = categories.Clean(list(values[i]))
		}
	}
	if len(found) == 0 {
		return Categories{}, ErrFailed
	}
	return Categories{Found: found, Tokens: answer.Tokens}, nil
}
