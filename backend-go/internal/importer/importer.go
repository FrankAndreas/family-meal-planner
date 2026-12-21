// Package importer turns an inbox item into a recipe draft, after a parent released it (importer.py). In order, stopping
// at the first that works:
//  1. links (the pasted URL, or links in the mail) give the page's schema.org Recipe, no AI;
//  2. a fetched page without one: the AI reads the page's text;
//  3. the mail itself: the AI reads its text and all its pictures in one go.
//
// A pasted text goes straight to 3: its link is only the source, never fetched.
// A draft in another language than the family's (DEFAULT_LANGUAGE) is then translated, the original kept with it;
// Swissmilk never, it uses no AI.
//
// It runs in a goroutine of its own, so the request returns at once and the inbox page polls. It never holds a
// transaction while it fetches, reads pictures or asks the AI: the one database connection is for the requests too.
package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/inbox"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/jsonld"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/memtrim"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/microdata"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/swissmilk"
)

const (
	// MaxLinks is how many of a mail's links are followed.
	MaxLinks = 3
)

// loginWalls are pages that show nothing without a login: following them only costs time.
var loginWalls = []string{"facebook.com", "fb.com", "fb.watch", "instagram.com", "tiktok.com"}

// NotTranslated is said in the draft's "Bitte pruefen" when the translation didn't work: the Translate button can still
// do it later.
var NotTranslated = map[string]string{
	"de": "Konnte nicht übersetzt werden – das geht später mit «Auf Deutsch übersetzen» beim Rezept.",
	"en": "Could not be translated – use “Translate into English” on the recipe later.",
}

// aiOff is said instead when the AI is switched off: then the button can't either.
var aiOff = map[string]string{
	"de": "Nicht übersetzt: Die KI ist ausgeschaltet.",
	"en": "Not translated: the AI is switched off.",
}

// Importer runs imports.
type Importer struct {
	DB       *sql.DB
	Settings config.Settings
	AI       ai.Client
	// Fetcher reads the pages links name, Swissmilk its recipes and photos
	Fetcher   *fetch.Fetcher
	Swissmilk *swissmilk.Client
	// Now is the clock (nil: the real one)
	Now func() time.Time
	// Log is where an unexpected failure is logged (nil: the default logger)
	Log *slog.Logger

	wg sync.WaitGroup
}

func (i *Importer) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now().UTC()
}

func (i *Importer) log() *slog.Logger {
	if i.Log != nil {
		return i.Log
	}
	return slog.Default()
}

// Start runs the import of an item in a goroutine of its own, for the person who released it.
func (i *Importer) Start(itemID, userID int64) {
	i.wg.Add(1)
	go func() {
		defer i.wg.Done()
		i.Run(context.Background(), itemID, userID)
	}()
}

// Wait returns when the imports started so far are done (tests, and the end of the process).
func (i *Importer) Wait() { i.wg.Wait() }

// Run is run: the import itself. Whatever goes wrong, the item ends as failed (to try again), not processing for ever;
// an unexpected error is logged for whoever looks into it.
func (i *Importer) Run(ctx context.Context, itemID, userID int64) {
	defer memtrim.Soon()
	tx := q.New(i.DB)
	item, err := tx.InboxItemByID(ctx, itemID)
	if err != nil {
		return
	}
	user, err := tx.UserByID(ctx, userID)
	if err != nil {
		return
	}
	err = i.process(ctx, item, user)
	if err == nil {
		return
	}
	var refused *apierr.Refused
	code := "ai_failed"
	switch {
	case errors.As(err, &refused):
		// e.g. ai_off or ai_limit from TakeCall
		code = refused.Code
	case errors.Is(err, ai.ErrFailed):
	default:
		i.log().Error("Processing inbox item failed", "item", itemID, "error", err)
	}
	if err := inbox.Fail(context.WithoutCancel(ctx), i.DB, itemID, code); err != nil {
		i.log().Error("Could not mark inbox item failed", "item", itemID, "error", err)
	}
}

func (i *Importer) language() string { return i.Settings.DefaultLanguage }

// pyNum is a number as Python keeps it in a draft: the default servings the int 4, every other value a float.
type pyNum struct {
	V     float64
	IsInt bool
}

// MarshalJSON writes 4 or 4.0 (stored.Dumps lays the text out as Python does).
func (n pyNum) MarshalJSON() ([]byte, error) {
	if n.IsInt {
		return []byte(strconv.FormatFloat(n.V, 'f', -1, 64)), nil
	}
	return []byte(stored.Float(n.V, 64)), nil
}

// original is the recipe's text before a translation: draft["original"], in Python's key order.
type original struct {
	Title       string        `json:"title"`
	Ingredients []ai.NameNote `json:"ingredients"`
	Steps       []string      `json:"steps"`
	Notes       string        `json:"notes"`
	Tags        []string      `json:"tags"`
	Language    string        `json:"language"`
}

// pageIngredients are the ingredients of a draft read from a page: ingredient_parse.parse_line makes a whole amount an
// int there (2, not 2.0), while the AI's draft always has floats.
type pageIngredients []recipes.Ingredient

func (l pageIngredients) MarshalJSON() ([]byte, error) {
	type ingredient struct {
		Amount *pyNum  `json:"amount"`
		Unit   *string `json:"unit"`
		Name   string  `json:"name"`
		Note   string  `json:"note"`
	}
	out := make([]ingredient, len(l))
	for n, i := range l {
		out[n] = ingredient{Unit: i.Unit, Name: i.Name, Note: i.Note}
		if i.Amount != nil {
			a := *i.Amount
			out[n].Amount = &pyNum{a, a == math.Trunc(a) && !math.IsInf(a, 0)}
		}
	}
	return json.Marshal(out)
}

func (l *pageIngredients) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, (*[]recipes.Ingredient)(l))
}

// pageDraft is a draft read from a page (jsonld, microdata or Swissmilk), as Python's dict has it after the importer
// replaced "image_url" by "photo": the keys in the order they were added.
type pageDraft struct {
	Title        string          `json:"title"`
	Servings     pyNum           `json:"servings"`
	ServingsUnit *string         `json:"servings_unit"`
	PrepMinutes  *int64          `json:"prep_minutes"`
	CookMinutes  *int64          `json:"cook_minutes"`
	Ingredients  pageIngredients `json:"ingredients"`
	Steps        []string        `json:"steps"`
	Tags         []string        `json:"tags"`
	Categories   []string        `json:"categories"`
	Notes        string          `json:"notes"`
	Language     *string         `json:"language"`
	SourceURL    string          `json:"source_url"`
	Uncertain    []string        `json:"uncertain"`
	Photo        *string         `json:"photo"`
	Original     *original       `json:"original,omitempty"`
}

// aiDraft is a draft the AI read: its keys in the order the AI's validated draft has them, then what the importer adds.
type aiDraft struct {
	Title        string               `json:"title"`
	Servings     pyNum                `json:"servings"`
	ServingsUnit *string              `json:"servings_unit"`
	PrepMinutes  *int64               `json:"prep_minutes"`
	CookMinutes  *int64               `json:"cook_minutes"`
	Ingredients  []recipes.Ingredient `json:"ingredients"`
	Steps        []string             `json:"steps"`
	Tags         []string             `json:"tags"`
	Categories   []string             `json:"categories"`
	Notes        string               `json:"notes"`
	Uncertain    []string             `json:"uncertain"`
	Language     *string              `json:"language"`
	// ImageAttachment is the attachment index of the picture the AI chose (a mail's or scan's), absent for a page or text
	ImageAttachment *int64    `json:"image_attachment,omitempty"`
	SourceURL       *string   `json:"source_url"`
	Original        *original `json:"original,omitempty"`
}

// draftParts is what both kinds of draft share, so the translation can work on either.
type draftParts struct {
	title        *string
	ingredients  *[]recipes.Ingredient
	steps, tags  *[]string
	notes        *string
	language     *string
	uncertain    *[]string
	originalSlot **original
}

func (d *pageDraft) parts() draftParts {
	return draftParts{&d.Title, (*[]recipes.Ingredient)(&d.Ingredients), &d.Steps, &d.Tags, &d.Notes, d.Language, &d.Uncertain, &d.Original}
}

func (d *aiDraft) parts() draftParts {
	return draftParts{&d.Title, &d.Ingredients, &d.Steps, &d.Tags, &d.Notes, d.Language, &d.Uncertain, &d.Original}
}

// translated is _translated: the draft in the family's language, its text before kept as "original"; as it was if its
// language is unknown, already the family's, or the AI can't (off, its hourly limit, a failed answer). setLanguage
// stores the new language in the draft.
func (i *Importer) translated(ctx context.Context, item q.InboxItem, user q.User, p draftParts, setLanguage func(string)) error {
	target := i.language()
	if p.language == nil || (*p.language != "de" && *p.language != "en") || *p.language == target {
		return nil
	}
	text := ai.Text{Title: *p.title, Steps: append([]string{}, *p.steps...), Notes: *p.notes, Tags: append([]string{}, *p.tags...)}
	text.Ingredients = make([]ai.NameNote, len(*p.ingredients))
	for n, ing := range *p.ingredients {
		text.Ingredients[n] = ai.NameNote{Name: ing.Name, Note: ing.Note}
	}
	call, err := ai.TakeCall(ctx, i.DB, ai.FromConfig(i.Settings), i.now(), user.ID, "translate", &item.ID, nil)
	var done ai.Translation
	if err == nil {
		done, err = i.AI.Translate(ctx, text, target)
	}
	var refused *apierr.Refused
	errors.As(err, &refused)
	off, limit := refused != nil && refused.Code == "ai_off", refused != nil && refused.Code == "ai_limit"
	if off || limit || errors.Is(err, ai.ErrFailed) {
		message := NotTranslated[target]
		if off {
			message = aiOff[target]
		}
		*p.uncertain = append(append([]string{}, *p.uncertain...), message)
		return nil
	}
	if err != nil {
		return err
	}
	if err := db.InTx(ctx, i.DB, func(tx *q.Queries) error { return ai.SetTokens(ctx, tx, call, done.Tokens) }); err != nil {
		return err
	}
	before := &original{Title: text.Title, Ingredients: text.Ingredients, Steps: text.Steps, Notes: text.Notes, Tags: text.Tags, Language: *p.language}
	merged := make([]recipes.Ingredient, 0, len(*p.ingredients))
	for n, old := range *p.ingredients {
		if n < len(done.Text.Ingredients) {
			old.Name, old.Note = done.Text.Ingredients[n].Name, done.Text.Ingredients[n].Note
		}
		merged = append(merged, old)
	}
	*p.title, *p.steps, *p.notes, *p.tags, *p.ingredients = done.Text.Title, done.Text.Steps, done.Text.Notes, done.Text.Tags, merged
	setLanguage(target)
	*p.originalSlot = before
	return nil
}

// photo is _photo: the picture a recipe page names, stored; nil if it can't be had.
func (i *Importer) photo(ctx context.Context, link *string) (*string, error) {
	if link == nil || *link == "" {
		return nil, nil
	}
	page, err := i.Fetcher.Get(ctx, *link, fetch.Options{Accept: []string{"image/"}})
	if err != nil {
		return nil, ignoreFetch(err)
	}
	return i.store(ctx, page.Body)
}

// store keeps a picture as a photo; nil if it can't be read.
func (i *Importer) store(ctx context.Context, data []byte) (*string, error) {
	name, err := photos.In(i.Settings.DataDir).Store(ctx, data)
	if errors.Is(err, photos.ErrUnreadable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &name, nil
}

// ignoreFetch: a page that can't be had is nothing to stop for; anything else (the process ends) is.
func ignoreFetch(err error) error {
	if errors.Is(err, fetch.ErrFailed) || errors.Is(err, fetch.ErrRefused) {
		return nil
	}
	return err
}

func toPage(d recipes.Draft, photo *string) pageDraft {
	return pageDraft{
		Title: d.Title, Servings: pyNum{d.Servings, d.ServingsAreInt}, ServingsUnit: d.ServingsUnit, PrepMinutes: d.PrepMinutes,
		CookMinutes: d.CookMinutes, Ingredients: pageIngredients(d.Ingredients), Steps: d.Steps, Tags: d.Tags, Categories: d.Categories,
		Notes: d.Notes, Language: d.Language, SourceURL: d.SourceURL, Uncertain: d.Uncertain, Photo: photo,
	}
}

// swissmilkDraft is _swissmilk_draft: a Swissmilk page read without any AI, its photo from Swissmilk's photo host.
func (i *Importer) swissmilkDraft(ctx context.Context, page fetch.Page) (*pageDraft, error) {
	draft, ok := swissmilk.Draft(page)
	if !ok {
		return nil, nil
	}
	var photo *string
	if draft.ImageURL != nil {
		data, err := i.Swissmilk.OriginalPhoto(ctx, *draft.ImageURL)
		if err != nil {
			if err := ignoreFetch(err); err != nil {
				return nil, err
			}
		} else if photo, err = i.store(ctx, data); err != nil {
			return nil, err
		}
	}
	d := toPage(draft, photo)
	return &d, nil
}

// fromSwissmilk is _from_swissmilk.
func (i *Importer) fromSwissmilk(ctx context.Context, link string) (*pageDraft, error) {
	address, ok := swissmilk.PageURL(link)
	if !ok {
		return nil, nil
	}
	page, err := i.Swissmilk.Page(ctx, address)
	if err != nil {
		return nil, ignoreFetch(err)
	}
	return i.swissmilkDraft(ctx, page)
}

// Hostname is urlsplit(link).hostname, lower case; false where urlsplit raises.
func Hostname(link string) (string, bool) {
	rest := link
	if _, after, ok := strings.Cut(link, "://"); ok {
		rest = after
	} else if strings.HasPrefix(link, "//") {
		rest = link[2:]
	} else {
		return "", true
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest = rest[at+1:]
	}
	if strings.Contains(rest, "[") != strings.Contains(rest, "]") {
		return "", false
	}
	if strings.HasPrefix(rest, "[") {
		host, _, _ := strings.Cut(rest[1:], "]")
		return strings.ToLower(host), true
	}
	host, _, _ := strings.Cut(rest, ":")
	return strings.ToLower(host), true
}

// followable is _followable.
func followable(link string) bool {
	host, ok := Hostname(link)
	if !ok {
		return false
	}
	for _, wall := range loginWalls {
		if host == wall || strings.HasSuffix(host, "."+wall) {
			return false
		}
	}
	return true
}

// askAI is _ask_ai: one counted call to read text and pictures.
func (i *Importer) askAI(ctx context.Context, item q.InboxItem, user q.User, text string, images [][]byte) (ai.ReadResult, error) {
	call, err := ai.TakeCall(ctx, i.DB, ai.FromConfig(i.Settings), i.now(), user.ID, "import", &item.ID, nil)
	if err != nil {
		return ai.ReadResult{}, err
	}
	result, err := i.AI.Read(ctx, text, images)
	if err != nil {
		return ai.ReadResult{}, err
	}
	if err := db.InTx(ctx, i.DB, func(tx *q.Queries) error { return ai.SetTokens(ctx, tx, call, result.Tokens) }); err != nil {
		return ai.ReadResult{}, err
	}
	return result, nil
}

func fromAI(r ai.ReadResult) aiDraft {
	d := r.Draft
	return aiDraft{
		Title: d.Title, Servings: pyNum{d.Servings, r.ServingsAreInt}, ServingsUnit: d.ServingsUnit, PrepMinutes: d.PrepMinutes,
		CookMinutes: d.CookMinutes, Ingredients: d.Ingredients, Steps: d.Steps, Tags: d.Tags, Categories: d.Categories,
		Notes: d.Notes, Uncertain: d.Uncertain, Language: d.Language,
	}
}

func (i *Importer) finish(ctx context.Context, item q.InboxItem, draft any, raw *string) error {
	text, err := stored.Dumps(draft)
	if err != nil {
		return err
	}
	return inbox.Finish(ctx, i.DB, item.ID, text, raw)
}

func (i *Importer) finishPage(ctx context.Context, item q.InboxItem, user q.User, d *pageDraft, translate bool) error {
	if translate {
		if err := i.translated(ctx, item, user, d.parts(), func(l string) { d.Language = &l }); err != nil {
			return err
		}
	}
	return i.finish(ctx, item, d, nil)
}

func (i *Importer) finishAI(ctx context.Context, item q.InboxItem, user q.User, d *aiDraft, raw string) error {
	if err := i.translated(ctx, item, user, d.parts(), func(l string) { d.Language = &l }); err != nil {
		return err
	}
	return i.finish(ctx, item, d, &raw)
}

func (i *Importer) process(ctx context.Context, item q.InboxItem, user q.User) error {
	var content *mail.Decoded
	var links []string
	files := inbox.In(i.Settings.DataDir)
	switch item.Kind {
	case inbox.KindURL:
		links = []string{item.Url.String}
	default:
		raw, err := files.ReadRaw(item.ID)
		if err != nil {
			return err
		}
		c := mail.Read(raw)
		content = &c
		if item.Kind != inbox.KindText {
			for _, link := range c.Links {
				if followable(link) && len(links) < MaxLinks {
					links = append(links, link)
				}
			}
		}
	}

	var withoutRecipe *fetch.Page
	swissmilkUnreadable := false
	for _, link := range links {
		if swissmilk.IsSwissmilk(link) {
			// Swissmilk: only its own hosts, only its structured data, never the AI (spec 2026-11-01)
			draft, err := i.fromSwissmilk(ctx, link)
			if err != nil {
				return err
			}
			if draft != nil {
				return i.finishPage(ctx, item, user, draft, false)
			}
			swissmilkUnreadable = true
			continue
		}
		page, err := i.Fetcher.Page(ctx, link)
		if err != nil {
			if err := ignoreFetch(err); err != nil {
				return err
			}
			continue
		}
		if swissmilk.IsSwissmilk(page.URL) {
			// Reached by a redirect (a newsletter's click tracker): still Swissmilk, still never the AI
			draft, err := i.swissmilkDraft(ctx, page)
			if err != nil {
				return err
			}
			if draft != nil {
				return i.finishPage(ctx, item, user, draft, false)
			}
			swissmilkUnreadable = true
			continue
		}
		draft, ok := jsonld.FromHTML(page.Text(), page.URL)
		if !ok {
			draft, ok = microdata.FromHTML(page.Text(), page.URL, nil)
		}
		if ok {
			photo, err := i.photo(ctx, draft.ImageURL)
			if err != nil {
				return err
			}
			d := toPage(draft, photo)
			return i.finishPage(ctx, item, user, &d, true)
		}
		if withoutRecipe == nil {
			p := page
			withoutRecipe = &p
		}
	}

	// A page without recipe data: the AI reads it, unless the mail brings pictures (screenshots are the recipe; a link
	// in a mail footer isn't). If the AI finds nothing on the page, the mail itself is still tried.
	mailHasPictures := content != nil && len(content.Images) > 0
	if withoutRecipe != nil && !mailHasPictures {
		text, _ := mail.HTMLText(withoutRecipe.Text())
		result, err := i.askAI(ctx, item, user, text, nil)
		switch {
		case errors.Is(err, ai.ErrFailed):
			if content == nil || content.Text == "" {
				return err
			}
		case err != nil:
			return err
		default:
			d := fromAI(result)
			d.SourceURL = &withoutRecipe.URL
			return i.finishAI(ctx, item, user, &d, result.Raw)
		}
	}

	if content != nil && (content.Text != "" || len(content.Images) > 0) {
		// A pasted text's subject is only its own first line
		text := content.Text
		if item.Kind != inbox.KindText {
			text = "Betreff: " + item.Subject + "\n\n" + content.Text
		}
		images := make([][]byte, len(content.Images))
		for n, img := range content.Images {
			images[n] = img.Data
		}
		result, err := i.askAI(ctx, item, user, text, images)
		if err != nil {
			return err
		}
		d := fromAI(result)
		// The picture the AI named (counted among those it got), else the first it got: as an attachment index, decoded
		// again when saving
		if len(result.Sent) > 0 {
			chosen := result.Sent[0]
			if n := result.ImageIndex; n != nil && 0 <= *n && int(*n) < len(result.Sent) {
				chosen = result.Sent[*n]
			}
			index := int64(content.Images[chosen].Index)
			d.ImageAttachment = &index
		}
		switch {
		case item.Kind == inbox.KindText:
			if item.Url.Valid {
				d.SourceURL = &item.Url.String
			}
		case len(links) > 0:
			d.SourceURL = &links[0]
		}
		return i.finishAI(ctx, item, user, &d, result.Raw)
	}

	code := "nothing_found"
	if swissmilkUnreadable {
		code = "swissmilk_unreadable"
	}
	return inbox.Fail(ctx, i.DB, item.ID, code)
}
