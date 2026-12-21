package api

// Saving a draft from the inbox as a recipe (recipes_api.create_recipe with inbox_item_id): the item's kind becomes the
// recipe's source, its photo is taken over, and the item is done.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/inbox"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/memtrim"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pyjson"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

// draftMembers are the keys of a stored draft, nil for none.
func draftMembers(item q.InboxItem) map[string]json.RawMessage {
	pairs, ok := pyjson.Members([]byte(item.Draft.String))
	if !item.Draft.Valid || !ok {
		return nil
	}
	out := make(map[string]json.RawMessage, len(pairs))
	for _, p := range pairs {
		out[p.Key] = p.Value
	}
	return out
}

// draftPhoto is _draft_photo: the draft's photo, fetched from the recipe page already, or the mail picture the AI chose
// (decoded again). Never inside a transaction.
func (s *server) draftPhoto(ctx context.Context, item q.InboxItem, draft map[string]json.RawMessage) (photo sql.NullString, made bool, err error) {
	var name string
	if json.Unmarshal(draft["photo"], &name) == nil && name != "" {
		if _, ok := photos.In(s.Settings.DataDir).Path(name); ok {
			return sql.NullString{String: name, Valid: true}, false, nil
		}
	}
	var index *int64
	if item.Kind != inbox.KindMail && item.Kind != inbox.KindScan || json.Unmarshal(draft["image_attachment"], &index) != nil || index == nil {
		return sql.NullString{}, false, nil
	}
	raw, err := inbox.In(s.Settings.DataDir).ReadRaw(item.ID)
	if err != nil {
		// Its file gone (a database restored without the inbox folder): the recipe is saved without a picture
		return sql.NullString{}, false, nil
	}
	kind, data, ok := mail.Attachment(raw, int(*index))
	if !ok || !strings.HasPrefix(kind, "image/") {
		return sql.NullString{}, false, nil
	}
	name, err = photos.In(s.Settings.DataDir).Store(ctx, data)
	memtrim.Soon()
	if errors.Is(err, photos.ErrUnreadable) {
		return sql.NullString{}, false, nil
	}
	return sql.NullString{String: name, Valid: err == nil}, err == nil, err
}

// object is a JSON object whose members keep their order and are written as they are.
type object []pyjson.Pair

// MarshalJSON implements json.Marshaler.
func (o object) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, p := range o {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := json.Marshal(p.Key)
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, key...), ':'), p.Value...)
	}
	return append(out, '}'), nil
}

// draftOriginal is _draft_original: translated while imported, the text before, to show as the original. Its ingredients
// follow the saved ones (the original is shown by position): each saved one takes the original of the draft's ingredient
// it still is (by name), one added or renamed while checking the draft its own text. "" for none.
func draftOriginal(draft map[string]json.RawMessage, saved []q.InsertIngredientParams) (string, error) {
	members, ok := pyjson.Members(draft["original"])
	if !ok {
		return "", nil
	}
	var before []json.RawMessage
	at := -1
	for i, m := range members {
		if m.Key == "ingredients" && json.Unmarshal(m.Value, &before) == nil && before != nil {
			at = i
		}
	}
	if at < 0 {
		return "", nil
	}
	var translated []struct {
		Name any `json:"name"`
	}
	_ = json.Unmarshal(draft["ingredients"], &translated)
	names := make([]string, len(translated))
	for i, t := range translated {
		if s, ok := t.Name.(string); ok {
			names[i] = s
		}
	}
	taken := map[int]bool{}
	ingredients := []any{}
	for _, ing := range saved {
		match := -1
		for n, name := range names {
			if name == ing.Name && !taken[n] {
				match = n
				break
			}
		}
		var object map[string]json.RawMessage
		if match >= 0 && match < len(before) && json.Unmarshal(before[match], &object) == nil && object != nil {
			taken[match] = true
			ingredients = append(ingredients, before[match])
		} else {
			ingredients = append(ingredients, struct {
				Name string `json:"name"`
				Note string `json:"note"`
			}{ing.Name, ing.Note})
		}
	}
	list, err := stored.Dumps(ingredients)
	if err != nil {
		return "", err
	}
	out := append(object(nil), members...)
	out[at].Value = json.RawMessage(list)
	return stored.Dumps(out)
}

// createFromInbox saves the checked draft of an inbox item as a recipe. The picture is decoded before the transaction,
// never inside it; the item must still be a draft inside it, so a second save at the same moment is refused.
func (s *server) createFromInbox(ctx context.Context, data recipeData, itemID int64) (*recipeOutput, error) {
	me := auth.FromContext(ctx)
	item, err := inbox.Visible(ctx, q.New(s.DB), itemID, me)
	if err == nil {
		err = inbox.CheckDraft(item)
	}
	if err != nil {
		return nil, apierr.Answer(err)
	}
	draft := draftMembers(item)
	photo, made, err := s.draftPhoto(ctx, item, draft)
	if err != nil {
		return nil, err
	}
	original, err := draftOriginal(draft, data.ingredients)
	if err != nil {
		return nil, err
	}
	// A recipe saved from the inbox has its original set: JSON null when there is none, as SQLAlchemy writes None
	if original == "" {
		original = "null"
	}
	var id int64
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		current, err := inbox.Visible(ctx, tx, itemID, me)
		if err == nil {
			err = inbox.CheckDraft(current)
		}
		if err != nil {
			return err
		}
		tagList, err := recipes.NormalizeTags(ctx, tx, data.tags, 0)
		if err != nil {
			return err
		}
		now := stored.Time{Time: s.Now()}
		id, err = tx.InsertRecipe(ctx, q.InsertRecipeParams{
			Title: data.title, Servings: data.servings, ServingsUnit: data.servingsUnit, PrepMinutes: data.prep,
			CookMinutes: data.cook, Steps: stored.StringList{V: data.steps}, Tags: stored.StringList{V: tagList},
			Categories: stored.AnyList{V: toAny(data.categories)}, Notes: data.notes, SourceKind: item.Kind,
			SourceUrl: data.sourceURL, Language: data.language, Photo: photo, CreatedBy: sql.NullInt64{Int64: me.ID, Valid: true},
			CreatedAt: now, UpdatedAt: now, Original: sql.NullString{String: original, Valid: true},
		})
		if err != nil {
			return err
		}
		if err := insertIngredients(ctx, tx, id, data.ingredients); err != nil {
			return err
		}
		return tx.InboxItemDone(ctx, q.InboxItemDoneParams{RecipeID: sql.NullInt64{Int64: id, Valid: true}, ID: itemID})
	})
	if err != nil {
		if made {
			// The photo this save made has no recipe: nothing could ever serve or remove it
			photos.In(s.Settings.DataDir).Delete(photo.String)
		}
		return nil, apierr.Answer(err)
	}
	return s.answer(ctx, id, me.ID)
}
