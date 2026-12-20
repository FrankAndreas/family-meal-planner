// Package swissmilk is the only code that talks to Swissmilk (swissmilk.ch): fixed addresses, structured data only,
// never the AI (spec 2026-11-01-swissmilk-search-design, swissmilk.py). Its route comes with the use-up routes.
package swissmilk

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/jsonld"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/microdata"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

const (
	PageHost  = "www.swissmilk.ch"
	PhotoHost = "api.swissmilk.ch"
	Search    = "https://www.swissmilk.ch/de/suche/?q="
	// MaxCandidates is how many recipes of a search page are looked at.
	MaxCandidates = 12
	// ThumbSide is the longest side of a search result's photo, ThumbQuality its JPEG quality: search results show
	// small photos, kept small in the cache too.
	ThumbSide    = 320
	ThumbQuality = 85
	PhotoPrefix  = "https://" + PhotoHost + "/wp-content/uploads/"
	// MaxIngredients and MaxName cap a recipe read from Swissmilk.
	MaxIngredients = 60
	MaxName        = 200
	// CacheTime: pages and photos are kept for a day: a family's searches repeat, and Swissmilk shouldn't see every one.
	CacheTime    = 24 * time.Hour
	CacheEntries = 500
	// PhotoKeys: photo keys handed out by searches are kept apart from the page cache, so many recipe pages never push out
	// the keys of results still on screen (only addresses, so many fit).
	PhotoKeys = 5000
)

var (
	recipePath = regexp.MustCompile(`^/de/rezepte-kochideen/rezepte/[A-Za-z0-9_]+/[a-z0-9-]+/$`)
	// The recipe number in any language's address: /rezepte/<ID>/, /recettes/<ID>/, /ricette/<ID>/
	recipeNumber = regexp.MustCompile(`/(?:rezepte|recettes|ricette)/([A-Za-z0-9_]+)/[^/]+/?$`)
	link         = regexp.MustCompile(`href=["']([^"'#]+)["']`)
	whitespace   = regexp.MustCompile(`\s+`)
)

// ErrUnknownKey is a photo key no search handed out.
var ErrUnknownKey = errors.New("unknown photo key")

// realIngredient: Swissmilk marks ingredient rows with the class "Ingredient"; equipment ("ofenfeste Form ca. 2 l") has
// none.
func realIngredient(attrs map[string]string) bool {
	for _, c := range pytext.Split(attrs["class"]) {
		if c == "Ingredient" {
			return true
		}
	}
	return false
}

// splitList: "Salz, Pfeffer, Muskatnuss" (no amount, every part a noun) is three ingredients, not one with a note.
func splitList(i recipes.Ingredient) []recipes.Ingredient {
	if i.Amount != nil || i.Note == "" {
		return []recipes.Ingredient{i}
	}
	parts := []string{i.Name}
	for _, p := range strings.Split(i.Note, ",") {
		parts = append(parts, pytext.Strip(p))
	}
	for _, p := range parts {
		first, _ := utf8.DecodeRuneInString(p)
		if p == "" || !unicode.IsUpper(first) {
			return []recipes.Ingredient{i}
		}
	}
	out := make([]recipes.Ingredient, len(parts))
	for n, p := range parts {
		out[n] = recipes.Ingredient{Name: p}
	}
	return out
}

// ReadRecipe is read_recipe: a recipe draft from a Swissmilk recipe page, or false if it has none.
func ReadRecipe(page, pageURL string) (recipes.Draft, bool) {
	node := microdata.RecipeNode(page, realIngredient)
	if node == nil {
		return recipes.Draft{}, false
	}
	images, _ := node["image"].([]any)
	lines := []any{}
	if found, ok := node["recipeIngredient"].([]any); ok {
		for _, line := range found {
			lines = append(lines, strings.ReplaceAll(line.(string), "*", ""))
		}
	}
	node["recipeIngredient"] = lines
	node["image"] = nil
	for _, image := range images {
		if s := image.(string); strings.HasPrefix(s, PhotoPrefix) {
			node["image"] = s
			break
		}
	}
	draft, ok := jsonld.FromNode(node, pageURL)
	if !ok {
		return recipes.Draft{}, false
	}
	var all []recipes.Ingredient
	for _, i := range draft.Ingredients {
		all = append(all, splitList(i)...)
	}
	draft.Ingredients = []recipes.Ingredient{}
	for _, i := range all {
		if i.Name != "" && len(draft.Ingredients) < MaxIngredients {
			i.Name = pytext.Cut(i.Name, MaxName)
			draft.Ingredients = append(draft.Ingredients, i)
		}
	}
	draft.Title = pytext.Cut(whitespace.ReplaceAllString(draft.Title, " "), MaxName)
	return draft, true
}

// Draft is the recipe of a Swissmilk page.
func Draft(page fetch.Page) (recipes.Draft, bool) { return ReadRecipe(page.Text(), page.URL) }

func host(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.ToLower(u.Hostname()), ".")
}

// IsSwissmilk: anything on swissmilk.ch, however spelled ("swissmilk.ch", "www.swissmilk.ch.", "api.swissmilk.ch"): such
// a page is read without AI or not at all.
func IsSwissmilk(link string) bool {
	h := host(link)
	return h == "swissmilk.ch" || strings.HasSuffix(h, ".swissmilk.ch")
}

// PageURL is the address on Swissmilk's page host for a link to its pages (https, www, no trailing dot).
func PageURL(link string) (string, bool) {
	if h := host(link); h != "swissmilk.ch" && h != PageHost {
		return "", false
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", false
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	out := "https://" + PageHost + path
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, true
}

// IsRecipeURL: the plain host only: no login details ("x@") and no port in a link handed on to the family.
func IsRecipeURL(link string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Host == PageHost && u.RawQuery == "" && !u.ForceQuery &&
		recipePath.MatchString(u.EscapedPath())
}

// RecipeID is the recipe's number in any language's address.
func RecipeID(link string) (string, bool) {
	if !IsSwissmilk(link) {
		return "", false
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", false
	}
	m := recipeNumber.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return "", false
	}
	return m[1], true
}

// SearchURL is search_url.
func SearchURL(words []string) string { return Search + url.QueryEscape(strings.Join(words, " ")) }

// Candidates are the search page's recipe links, in its order: the first few, each once, only Swissmilk's own.
func Candidates(page string) []string {
	found := []string{}
	for _, m := range link.FindAllStringSubmatch(page, -1) {
		address, ok := fetch.Join("https://"+PageHost+"/", m[1])
		if !ok || !IsRecipeURL(address) || contains(found, address) {
			continue
		}
		found = append(found, address)
		if len(found) == MaxCandidates {
			break
		}
	}
	return found
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type entry struct {
	at    time.Time
	value any
}

// Client is the one way to Swissmilk: fetches with a cache, and only one fetch per page at a time.
type Client struct {
	// Fetcher fetches (the zero value is the real one)
	Fetcher *fetch.Fetcher
	// Now is the clock (nil: time.Now)
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]*list.Element
	order *list.List
	// Pages being fetched right now: a second search asking for the same page waits for it instead of fetching again
	inflight map[string]chan struct{}
	keys     map[string]*list.Element
	keyOrder *list.List
}

type cached struct {
	key string
	entry
}

type remembered struct {
	key, url string
	at       time.Time
}

// New is a client that fetches with f (nil: the real one).
func New(f *fetch.Fetcher) *Client {
	if f == nil {
		f = &fetch.Fetcher{}
	}
	c := &Client{Fetcher: f}
	c.ClearCache()
	return c
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// ClearCache forgets pages, photos, photo keys and the fetches under way.
func (c *Client) ClearCache() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache, c.order = map[string]*list.Element{}, list.New()
	c.keys, c.keyOrder = map[string]*list.Element{}, list.New()
	c.inflight = map[string]chan struct{}{}
}

// fresh is the cached value of key. c.mu is held.
func (c *Client) fresh(key string) (any, bool) {
	if el, ok := c.cache[key]; ok {
		if e := el.Value.(*cached); c.now().Sub(e.at) < CacheTime {
			return e.value, true
		}
	}
	return nil, false
}

// get is _cached: the cached value, else make(). Only one fetch per key at a time: others wait for it (until their
// context ends), and if it fails, one of them tries again. keep decides whether a value is worth keeping.
func get[T any](ctx context.Context, c *Client, key string, load func() (T, error), keep func(T) bool) (T, error) {
	var done chan struct{}
	for {
		c.mu.Lock()
		if v, ok := c.fresh(key); ok {
			c.mu.Unlock()
			return v.(T), nil
		}
		waiting := c.inflight[key]
		if waiting == nil {
			done = make(chan struct{})
			c.inflight[key] = done
		}
		c.mu.Unlock()
		if waiting == nil {
			break
		}
		select {
		case <-waiting:
			// Done: its value is in the cache now, or it failed and the loop makes one of us the next to try
		case <-ctx.Done():
			var zero T
			if errors.Is(ctx.Err(), context.Canceled) {
				return zero, ctx.Err()
			}
			return zero, fetch.Failed("deadline")
		}
	}
	defer func() {
		c.mu.Lock()
		// Only our own: after ClearCache a newer fetch of this key may be under way
		if c.inflight[key] == done {
			delete(c.inflight, key)
		}
		c.mu.Unlock()
		close(done)
	}()
	value, err := load()
	if err != nil {
		return value, err
	}
	if keep == nil || keep(value) {
		c.mu.Lock()
		if el, ok := c.cache[key]; ok {
			c.order.Remove(el)
		}
		c.cache[key] = c.order.PushBack(&cached{key, entry{c.now(), value}})
		for c.order.Len() > CacheEntries {
			oldest := c.order.Front()
			delete(c.cache, oldest.Value.(*cached).key)
			c.order.Remove(oldest)
		}
		c.mu.Unlock()
	}
	return value, nil
}

// Page is _get, the one network call: HTTPS to Swissmilk's page host, or its photo host, and nowhere else (also not by
// redirect); ended by ctx.
func (c *Client) Page(ctx context.Context, address string, accept ...string) (fetch.Page, error) {
	h := PageHost
	if strings.HasPrefix(address, PhotoPrefix) {
		h = PhotoHost
	}
	return c.Fetcher.Get(ctx, address, fetch.Options{Accept: accept, AllowedHosts: []string{h}})
}

// SearchLinks is search: Swissmilk's recipe links for these words; the same search within a day asks Swissmilk once.
func (c *Client) SearchLinks(ctx context.Context, words []string) ([]string, error) {
	address := SearchURL(words)
	// Nothing found is not kept: it may be a maintenance page rather than an answer
	return get(ctx, c, "search:"+address, func() ([]string, error) {
		page, err := c.Page(ctx, address)
		if err != nil {
			return nil, err
		}
		return Candidates(page.Text()), nil
	}, func(found []string) bool { return len(found) > 0 })
}

type recipeValue struct {
	draft recipes.Draft
	ok    bool
}

// Recipe is recipe: the draft of a recipe page, false if the page holds none. Only Swissmilk's recipe addresses.
func (c *Client) Recipe(ctx context.Context, address string) (recipes.Draft, bool, error) {
	if !IsRecipeURL(address) {
		return recipes.Draft{}, false, fetch.Refused(address)
	}
	v, err := get(ctx, c, "recipe:"+address, func() (recipeValue, error) {
		page, err := c.Page(ctx, address)
		if err != nil {
			return recipeValue{}, err
		}
		draft, ok := ReadRecipe(page.Text(), address)
		return recipeValue{draft, ok}, nil
	}, nil)
	return v.draft, v.ok, err
}

func checkPhoto(address string) error {
	u, err := url.Parse(address)
	if err != nil || !strings.HasPrefix(address, PhotoPrefix) || u.Hostname() != PhotoHost {
		return fetch.Refused(address)
	}
	return nil
}

var imageTypes = []string{"image/"}

// Photo is photo: a search result's photo, small.
func (c *Client) Photo(ctx context.Context, address string) ([]byte, error) {
	if err := checkPhoto(address); err != nil {
		return nil, err
	}
	return get(ctx, c, "photo:"+address, func() ([]byte, error) {
		page, err := c.Page(ctx, address, imageTypes...)
		if err != nil {
			return nil, err
		}
		return photos.Downscale(ctx, page.Body, ThumbSide, ThumbQuality)
	}, nil)
}

// OriginalPhoto is original_photo: the photo as Swissmilk has it, for a recipe taken over (stored at full size).
func (c *Client) OriginalPhoto(ctx context.Context, address string) ([]byte, error) {
	if err := checkPhoto(address); err != nil {
		return nil, err
	}
	page, err := c.Page(ctx, address, imageTypes...)
	if err != nil {
		return nil, err
	}
	return page.Body, nil
}

// RememberPhoto is remember_photo: a short key for a photo a search handed out; the photo endpoint serves only those.
func (c *Client) RememberPhoto(address string) string {
	sum := sha256.Sum256([]byte(address))
	key := hex.EncodeToString(sum[:])[:16]
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.keys[key]; ok {
		c.keyOrder.Remove(el)
	}
	c.keys[key] = c.keyOrder.PushBack(&remembered{key, address, c.now()})
	for c.keyOrder.Len() > PhotoKeys {
		oldest := c.keyOrder.Front()
		delete(c.keys, oldest.Value.(*remembered).key)
		c.keyOrder.Remove(oldest)
	}
	return key
}

// PhotoFor is photo_for: the photo address a key stands for, false for an unknown or old one.
func (c *Client) PhotoFor(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.keys[key]; ok {
		if r := el.Value.(*remembered); c.now().Sub(r.at) < CacheTime {
			return r.url, true
		}
	}
	return "", false
}

// Thumb is the small photo of a key a search handed out; ErrUnknownKey for any other, so the endpoint is never a way
// to fetch anything else.
func (c *Client) Thumb(ctx context.Context, key string) ([]byte, error) {
	address, ok := c.PhotoFor(key)
	if !ok {
		return nil, ErrUnknownKey
	}
	return c.Photo(ctx, address)
}
