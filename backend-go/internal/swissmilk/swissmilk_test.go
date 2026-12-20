package swissmilk_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/microdata"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/swissmilk"
)

// The pages are the Python tests' own (tests/pages).
func readPage(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "pages", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const url = "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"
const target = "/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"

var htmlType = map[string]string{"Content-Type": "text/html; charset=utf-8"}

func s(v *string) string {
	if v == nil {
		return "<nil>"
	}
	return *v
}

func TestReadsASwissmilkRecipe(t *testing.T) {
	draft, ok := swissmilk.ReadRecipe(readPage(t, "swissmilk-recipe.html"), url)
	if !ok {
		t.Fatal("no recipe")
	}
	if draft.Title != "Kartoffelgratin" || draft.Servings != 4 || draft.ServingsUnit != nil {
		t.Errorf("%q %v %v", draft.Title, draft.Servings, draft.ServingsUnit)
	}
	if *draft.PrepMinutes != 20 || *draft.CookMinutes != 50 {
		t.Errorf("%v %v", *draft.PrepMinutes, *draft.CookMinutes)
	}
	var names []string
	for _, i := range draft.Ingredients {
		names = append(names, i.Name)
	}
	want := []string{"mehligkochende Kartoffeln", "Milch", "Rahm", "Knoblauchzehen", "Salz", "Pfeffer", "Muskatnuss", "Gruyère AOP", "Butterflöckli"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("ingredients %q", names)
	}
	if i := draft.Ingredients[0]; *i.Amount != 800 || *i.Unit != "g" {
		t.Errorf("%+v", i)
	}
	if !regexp.MustCompile("nach Belieben").MatchString(draft.Ingredients[3].Note) {
		t.Errorf("note %q", draft.Ingredients[3].Note)
	}
	if len(draft.Steps) != 6 || draft.Steps[1] != "Kartoffelscheiben in die Form schichten." {
		t.Errorf("steps %q", draft.Steps)
	}
	if got := s(draft.ImageURL); got != "https://api.swissmilk.ch/wp-content/uploads/2019/06/kartoffelgratin-2560x1920.jpg" {
		t.Errorf("image %q", got)
	}
	found := false
	for _, tag := range draft.Tags {
		found = found || tag == "Vegetarisch"
	}
	if !found || draft.SourceURL != url {
		t.Errorf("tags %q source %q", draft.Tags, draft.SourceURL)
	}
}

func TestPageWithoutRecipeMicrodata(t *testing.T) {
	if _, ok := swissmilk.ReadRecipe("<html><body>Nichts</body></html>", url); ok {
		t.Error("a recipe")
	}
}

func TestGenericMicrodataKeepsAllRows(t *testing.T) {
	draft, ok := microdata.FromHTML(readPage(t, "swissmilk-recipe.html"), url, nil)
	if !ok || !regexp.MustCompile(`^ofenfeste Form`).MatchString(draft.Ingredients[0].Name) || draft.Title != "Kartoffelgratin" {
		t.Errorf("%+v %v", draft.Ingredients[0], ok)
	}
}

const first = "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"

func TestCandidatesFromTheSearchPage(t *testing.T) {
	page := `<a href="https://evil.example/de/rezepte-kochideen/rezepte/X/y/">x</a><a href="/de/suche/">s</a>` + readPage(t, "swissmilk-search.html")
	found := swissmilk.Candidates(page)
	pattern := regexp.MustCompile(`^https://www\.swissmilk\.ch/de/rezepte-kochideen/rezepte/[A-Za-z0-9_]+/[a-z0-9-]+/$`)
	seen := map[string]bool{}
	for _, u := range found {
		if !pattern.MatchString(u) {
			t.Errorf("%q", u)
		}
		seen[u] = true
	}
	if len(found) != 12 || found[0] != first || len(seen) != 12 {
		t.Errorf("%d candidates, first %q", len(found), found[0])
	}
}

func TestSearchURLEncodesWords(t *testing.T) {
	if got := swissmilk.SearchURL([]string{"Rüebli", "Salz & Pfeffer", "#1"}); got != "https://www.swissmilk.ch/de/suche/?q=R%C3%BCebli+Salz+%26+Pfeffer+%231" {
		t.Error(got)
	}
}

func client(world *fetchtest.Net) *swissmilk.Client { return swissmilk.New(world.Fetcher()) }

func TestRecipeAndPhotoRefuseOtherAddresses(t *testing.T) {
	world := fetchtest.New()
	c := client(world)
	if _, _, err := c.Recipe(context.Background(), "https://www.swissmilk.ch/de/suche/"); !errors.Is(err, fetch.ErrRefused) {
		t.Errorf("recipe: %v", err)
	}
	if _, err := c.Photo(context.Background(), "https://res.cloudinary.com/x.jpg"); !errors.Is(err, fetch.ErrRefused) {
		t.Errorf("photo: %v", err)
	}
	if got := world.Opened(); len(got) != 0 {
		t.Errorf("opened %v", got)
	}
}

func TestRecipeIsCached(t *testing.T) {
	world := fetchtest.New()
	world.Add("www.swissmilk.ch", target, fetchtest.Response{Header: htmlType, Body: []byte(readPage(t, "swissmilk-recipe.html"))})
	c := client(world)
	for range 2 {
		draft, ok, err := c.Recipe(context.Background(), first)
		if err != nil || !ok || draft.Title != "Kartoffelgratin" {
			t.Fatalf("%v %v %v", draft.Title, ok, err)
		}
	}
	if got := world.Links(); !reflect.DeepEqual(got, []string{first}) {
		t.Errorf("fetched %v", got)
	}
}

func bigPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 3000, 2000))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestPhotoIsDownscaledAndCached(t *testing.T) {
	if err := pictures.Start(); err != nil {
		t.Fatal(err)
	}
	world := fetchtest.New()
	address := swissmilk.PhotoPrefix + "2019/06/x.jpg"
	world.Add("api.swissmilk.ch", "/wp-content/uploads/2019/06/x.jpg", fetchtest.Response{Header: map[string]string{"Content-Type": "image/png"}, Body: bigPNG(t)})
	c := client(world)
	data, err := c.Photo(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Photo(context.Background(), address)
	if err != nil || !bytes.Equal(again, data) || len(world.Opened()) != 1 {
		t.Fatalf("%v, opened %v", err, world.Links())
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || max(config.Width, config.Height) != swissmilk.ThumbSide || swissmilk.ThumbSide != 320 {
		t.Errorf("%v %s %dx%d", err, format, config.Width, config.Height)
	}
}

func TestRecipeID(t *testing.T) {
	for link, want := range map[string]string{
		first: "LM_div_0812_03",
		"https://www.swissmilk.ch/fr/recettes-idees/recettes/LM_div_0812_03/gratin/?x=1": "LM_div_0812_03",
		"https://www.swissmilk.ch/de/suche/":                                             "",
	} {
		got, ok := swissmilk.RecipeID(link)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", link, got, ok)
		}
	}
	if !swissmilk.IsSwissmilk(first) || swissmilk.IsSwissmilk("https://swissmilk.ch.evil.example/") {
		t.Error("is_swissmilk")
	}
}

func TestOriginalPhotoOnlyFromSwissmilk(t *testing.T) {
	world := fetchtest.New()
	world.Add("api.swissmilk.ch", "/wp-content/uploads/a.jpg", fetchtest.Response{Header: map[string]string{"Content-Type": "image/jpeg"}, Body: []byte("raw")})
	c := client(world)
	got, err := c.OriginalPhoto(context.Background(), swissmilk.PhotoPrefix+"a.jpg")
	if err != nil || string(got) != "raw" {
		t.Errorf("%q %v", got, err)
	}
	if _, err := c.OriginalPhoto(context.Background(), "https://res.cloudinary.com/a.jpg"); !errors.Is(err, fetch.ErrRefused) {
		t.Errorf("%v", err)
	}
}

func TestPhotoKeysOutliveAFullCache(t *testing.T) {
	world := fetchtest.New()
	world.Dynamic("www.swissmilk.ch", func(string) fetchtest.Response {
		return fetchtest.Response{Header: htmlType, Body: []byte("<html></html>")}
	})
	c := client(world)
	key := c.RememberPhoto(swissmilk.PhotoPrefix + "a.jpg")
	for n := range swissmilk.CacheEntries + 50 {
		if _, _, err := c.Recipe(context.Background(), fmt.Sprintf("https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/X%d/y/", n)); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := c.PhotoFor(key); !ok || got != swissmilk.PhotoPrefix+"a.jpg" {
		t.Errorf("%q %v", got, ok)
	}
	// The cache holds no more than its limit: the first page is fetched again
	before := len(world.Opened())
	if _, _, err := c.Recipe(context.Background(), "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/X0/y/"); err != nil || len(world.Opened()) != before+1 {
		t.Errorf("%v, %d fetches", err, len(world.Opened())-before)
	}
	// and keys grow old
	now := time.Now()
	c.Now = func() time.Time { return now.Add(swissmilk.CacheTime + time.Second) }
	if _, ok := c.PhotoFor(key); ok {
		t.Error("an old key")
	}
}

func TestEverySpellingOfSwissmilk(t *testing.T) {
	for _, link := range []string{"https://swissmilk.ch/x", "https://www.swissmilk.ch./x", "https://api.swissmilk.ch/x", first} {
		if !swissmilk.IsSwissmilk(link) {
			t.Errorf("%s", link)
		}
	}
	if swissmilk.IsSwissmilk("https://notswissmilk.ch/x") {
		t.Error("notswissmilk.ch")
	}
	if got, ok := swissmilk.PageURL("http://swissmilk.ch./de/a/?b=1"); !ok || got != "https://www.swissmilk.ch/de/a/?b=1" {
		t.Errorf("%q %v", got, ok)
	}
	if _, ok := swissmilk.PageURL("https://api.swissmilk.ch/x"); ok {
		t.Error("api.swissmilk.ch has no pages")
	}
}

func TestCandidatesOnlyPlainSwissmilkAddresses(t *testing.T) {
	page := `<a href="//x@www.swissmilk.ch/de/rezepte-kochideen/rezepte/A1/b/">u</a>` +
		`<a href="https://www.swissmilk.ch:443/de/rezepte-kochideen/rezepte/A2/b/">p</a>` +
		`<a href="/de/rezepte-kochideen/rezepte/A3/b/">ok</a>`
	if got := swissmilk.Candidates(page); !reflect.DeepEqual(got, []string{"https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/A3/b/"}) {
		t.Errorf("%q", got)
	}
}

// counting is a Swissmilk whose answers take delay each and are counted; fail(n) says whether the n-th is a failure.
func counting(world *fetchtest.Net, body string, delay func(n int) time.Duration, fail func(n int) bool) *int {
	var mu sync.Mutex
	calls := new(int)
	world.Dynamic("www.swissmilk.ch", func(string) fetchtest.Response {
		mu.Lock()
		*calls++
		n := *calls
		mu.Unlock()
		r := fetchtest.Response{Header: htmlType, Body: []byte(body), Delay: delay(n)}
		if fail(n) {
			r.Status = http.StatusServiceUnavailable
		}
		return r
	})
	return calls
}

func never(int) bool { return false }

func TestOneFetchForAPageAskedTwiceAtOnce(t *testing.T) {
	world := fetchtest.New()
	calls := counting(world, readPage(t, "swissmilk-recipe.html"), func(int) time.Duration { return 300 * time.Millisecond }, never)
	c := client(world)
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = c.Recipe(context.Background(), first)
		}()
	}
	wg.Wait()
	if *calls != 1 {
		t.Errorf("%d fetches", *calls)
	}
}

func TestSearchPageIsCached(t *testing.T) {
	world := fetchtest.New()
	counting(world, readPage(t, "swissmilk-search.html"), func(int) time.Duration { return 0 }, never)
	c := client(world)
	a, err := c.SearchLinks(context.Background(), []string{"Kartoffeln"})
	b, err2 := c.SearchLinks(context.Background(), []string{"Kartoffeln"})
	if err != nil || err2 != nil || !reflect.DeepEqual(a, b) || len(a) != 12 {
		t.Fatalf("%v %v %d", err, err2, len(a))
	}
	if got := world.Links(); !reflect.DeepEqual(got, []string{"https://www.swissmilk.ch/de/suche/?q=Kartoffeln"}) {
		t.Errorf("%v", got)
	}
}

func TestWaitingForAnotherFetchEndsByTheDeadline(t *testing.T) {
	world := fetchtest.New()
	counting(world, readPage(t, "swissmilk-recipe.html"), func(int) time.Duration { return 3 * time.Second }, never)
	c := client(world)
	go func() { _, _, _ = c.Recipe(context.Background(), first) }()
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, _, err := c.Recipe(ctx, first)
	var e *fetch.Error
	if !errors.Is(err, fetch.ErrFailed) || !errors.As(err, &e) || e.Reason != "deadline" {
		t.Errorf("%v", err)
	}
	if time.Since(started) > 1500*time.Millisecond {
		t.Errorf("took %v", time.Since(started))
	}
}

func TestAfterAFailedFetchOneNewTry(t *testing.T) {
	world := fetchtest.New()
	calls := counting(world, readPage(t, "swissmilk-recipe.html"),
		func(int) time.Duration { return 300 * time.Millisecond }, func(n int) bool { return n == 1 })
	c := client(world)
	var mu sync.Mutex
	var results []string
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			draft, _, err := c.Recipe(context.Background(), first)
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, fetch.ErrFailed) {
				results = append(results, "failed")
			} else {
				results = append(results, draft.Title)
			}
		}()
		time.Sleep(20 * time.Millisecond)
	}
	wg.Wait()
	good := 0
	for _, r := range results {
		if r == "Kartoffelgratin" {
			good++
		}
	}
	if *calls != 2 || good != 4 {
		t.Errorf("%d fetches, results %v", *calls, results)
	}
}

func TestEmptySearchNotKept(t *testing.T) {
	world := fetchtest.New()
	counting(world, "<html>Wartungsarbeiten</html>", func(int) time.Duration { return 0 }, never)
	c := client(world)
	for range 2 {
		if got, err := c.SearchLinks(context.Background(), []string{"Kartoffeln"}); err != nil || len(got) != 0 {
			t.Fatalf("%v %v", got, err)
		}
	}
	if n := len(world.Opened()); n != 2 {
		t.Errorf("%d fetches", n)
	}
}

func TestClearDuringAFetchKeepsTheNewerOne(t *testing.T) {
	world := fetchtest.New()
	calls := counting(world, readPage(t, "swissmilk-recipe.html"), func(n int) time.Duration {
		if n == 1 {
			return 400 * time.Millisecond
		}
		return 800 * time.Millisecond
	}, never)
	c := client(world)
	ask := func() { _, _, _ = c.Recipe(context.Background(), first) }
	var firstDone, secondDone sync.WaitGroup
	firstDone.Add(1)
	go func() { defer firstDone.Done(); ask() }()
	time.Sleep(100 * time.Millisecond)
	c.ClearCache()
	secondDone.Add(1)
	go func() { defer secondDone.Done(); ask() }()
	firstDone.Wait()
	// The first fetch is over; the second is still on its way and a third asker waits for it
	ask()
	secondDone.Wait()
	if *calls != 2 {
		t.Errorf("%d fetches", *calls)
	}
}

func TestThumbOnlyForKeysASearchHandedOut(t *testing.T) {
	c := client(fetchtest.New())
	if _, err := c.Thumb(context.Background(), "0123456789abcdef"); !errors.Is(err, swissmilk.ErrUnknownKey) {
		t.Errorf("%v", err)
	}
}
