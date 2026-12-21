package api_test

// Recipe photos (tests/test_photos.py): any phone photo in, an upright JPEG of at most 1600 px without metadata out.
// Invented pictures only.

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"image"
	_ "image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
)

const jpegType = "image/jpeg"

func upload(w *apitest.World, as *apitest.Person, recipe map[string]any, data []byte, name, kind string) *http.Response {
	return w.SendFile(idPath(recipe, "/photo"), name, kind, data, as.Headers())
}

func photoName(out map[string]any) string {
	return strings.TrimPrefix(out["photo_url"].(string), "/api/photos/")
}

func sizeOf(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" {
		t.Fatalf("not a JPEG (%s): %v", format, err)
	}
	return cfg.Width, cfg.Height
}

func photosDir(w *apitest.World) string { return filepath.Join(w.DataDir, "photos") }

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestIphonePhotoUprightSmallAndClean(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	out := w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType))
	response := w.Get(out["photo_url"].(string), nil) // no login needed
	w.WantStatus(response, 200)
	body := w.Body(response)
	width, height := sizeOf(t, body)
	if max(width, height) != 1600 {
		t.Errorf("size %dx%d", width, height)
	}
	if height <= width {
		t.Errorf("not turned upright: %dx%d", width, height)
	}
	if apitest.HasExif(body) {
		t.Error("the photo still has its EXIF (position)")
	}
	if !strings.Contains(response.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("Cache-Control = %q", response.Header.Get("Cache-Control"))
	}
}

func TestHeicAccepted(t *testing.T) {
	w := apitest.New(t)
	heic, err := apitest.HEIC(3000, 2000)
	if err != nil {
		t.Fatalf("no HEIC encoder (libheif-plugin-x265 from dev.Dockerfile; CI and scripts/go-dev.sh have it): %v", err)
	}
	r := createRecipe(t, w, w.Admin, defaultTitle)
	out := upload(w, w.Admin, r, heic, "IMG_1.HEIC", "image/heic")
	w.WantStatus(out, 200)
	width, height := sizeOf(t, w.Body(w.Get(w.JSON(out)["photo_url"].(string), nil)))
	if width != 1600 || height != 1067 {
		t.Fatalf("size %dx%d, want 1600x1067", width, height)
	}
}

// A 48 MP HEIC from an iPhone is stored as a 1600 px JPEG without metadata (review focus 3).
func TestLargeHeicPhoto(t *testing.T) {
	w := apitest.New(t)
	heic, err := apitest.HEIC(8000, 6000)
	if err != nil {
		t.Fatalf("no HEIC encoder (libheif-plugin-x265 from dev.Dockerfile; CI and scripts/go-dev.sh have it): %v", err)
	}
	r := createRecipe(t, w, w.Admin, defaultTitle)
	out := upload(w, w.Admin, r, heic, "IMG_2.HEIC", "image/heic")
	w.WantStatus(out, 200)
	body := w.Body(w.Get(w.JSON(out)["photo_url"].(string), nil))
	if width, height := sizeOf(t, body); width != 1600 || height != 1200 {
		t.Fatalf("size %dx%d, want 1600x1200", width, height)
	}
	if apitest.HasExif(body) {
		t.Error("the photo has EXIF")
	}
}

func TestGarbageRefused(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	w.WantError(upload(w, w.Admin, r, []byte("not an image"), "x.jpg", jpegType), 400, "photo_unreadable")
}

func TestReplacingDeletesOldFile(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	first := photoName(w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType)))
	upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType)
	if _, err := os.Stat(filepath.Join(photosDir(w), first)); !os.IsNotExist(err) {
		t.Errorf("the old photo is still there: %v", err)
	}
	if n := len(entries(t, photosDir(w))); n != 1 {
		t.Errorf("%d files", n)
	}
}

func TestRemovePhoto(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType)
	out := w.JSON(w.Do("DELETE", idPath(r, "/photo"), nil, w.Admin))
	if out["photo_url"] != nil {
		t.Errorf("photo_url = %v", out["photo_url"])
	}
	if got := entries(t, photosDir(w)); len(got) != 0 {
		t.Errorf("files left: %v", got)
	}
}

func TestPhotoNameMustLookGenerated(t *testing.T) {
	w := apitest.New(t)
	w.WantStatus(w.Get("/api/photos/..%2Fmeals.db", nil), 404)
	w.WantStatus(w.Get("/api/photos/abc.jpg", nil), 404)
	w.WantStatus(w.Get("/api/photos/"+strings.Repeat("0", 32)+".jpg", nil), 404)
}

func TestTooLarge(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	// The real limit (Python's test lowers it to 10 bytes): one byte over 25 MiB
	big := make([]byte, photos.MaxBytes+1)
	w.WantError(upload(w, w.Admin, r, big, "x.jpg", jpegType), 413, "photo_too_large")
	// ... and exactly 25 MiB is not too large, just not a picture
	w.WantError(upload(w, w.Admin, r, big[:photos.MaxBytes], "x.jpg", jpegType), 400, "photo_unreadable")
}

func TestUploadNeedsLogin(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	w.WantStatus(w.SendFile(idPath(r, "/photo"), "x.jpg", jpegType, apitest.JPEG(40, 30, 0, false)), 401)
}

func TestUploadWithoutAFile(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	got := w.Do("POST", idPath(r, "/photo"), nil, w.Admin)
	w.WantStatus(got, 422)
	if detail := w.Detail(got).([]any)[0].(map[string]any); detail["type"] != "missing" {
		t.Fatalf("detail = %v", detail)
	}
	// A recipe that isn't there is found after the form is read
	missing := w.SendFile("/api/recipes/999/photo", "x.jpg", jpegType, apitest.JPEG(40, 30, 0, false), w.Admin.Headers())
	w.WantError(missing, 404, "recipe_not_found")
}

func TestDecompressionBombRefused(t *testing.T) {
	// Python lowers Pillow's limit to 1000 pixels; the limit here is the real 64 MP
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	bomb := apitest.BombPNG(12000, 12000)
	if len(bomb) > 1_000_000 {
		t.Fatalf("the bomb is %d bytes", len(bomb))
	}
	w.WantError(upload(w, w.Admin, r, bomb, "x.png", "image/png"), 400, "photo_unreadable")
	if got := entries(t, photosDir(w)); len(got) != 0 {
		t.Errorf("files left: %v", got)
	}
}

// Photo links: each runs against the world's fake web (api.PhotoFetcher stands behind an interface), and against the real
// fetcher over a fake internet (fake DNS and servers, nothing leaves the process).

const htmlType = "text/html; charset=utf-8"

func fromLink(w *apitest.World, as *apitest.Person, recipe map[string]any, link string) *http.Response {
	return w.Do("POST", idPath(recipe, "/photo-url"), fields{"url": link}, as)
}

// eachFetcher runs the test with the fake web, then with the real fetcher.
func eachFetcher(t *testing.T, run func(t *testing.T, w *apitest.World)) {
	t.Helper()
	t.Run("fake web", func(t *testing.T) { run(t, apitest.New(t)) })
	t.Run("real fetcher", func(t *testing.T) { run(t, apitest.New(t, apitest.WithRealFetcher())) })
}

func TestPhotoFromImageLink(t *testing.T) {
	eachFetcher(t, func(t *testing.T, w *apitest.World) {
		w.Web.Add("https://public.example/pic.jpg", jpegType, apitest.JPEG(4032, 3024, 6, true))
		r := createRecipe(t, w, w.Admin, defaultTitle)
		out := fromLink(w, w.Admin, r, "https://public.example/pic.jpg")
		w.WantStatus(out, 200)
		body := w.Body(w.Get(w.JSON(out)["photo_url"].(string), nil))
		width, height := sizeOf(t, body)
		if max(width, height) != 1600 || apitest.HasExif(body) {
			t.Fatalf("size %dx%d, exif %v", width, height, apitest.HasExif(body))
		}
	})
}

func TestPhotoFromPageLinkTakesThePagePicture(t *testing.T) {
	eachFetcher(t, func(t *testing.T, w *apitest.World) {
		page := `<html><head><meta property="og:image" content="/img/dish.jpg"></head><body>Rezept</body></html>`
		w.Web.Add("https://public.example/rezept", htmlType, []byte(page))
		w.Web.Add("https://public.example/img/dish.jpg", jpegType, apitest.JPEG(4032, 3024, 6, true))
		r := createRecipe(t, w, w.Admin, defaultTitle)
		out := fromLink(w, w.Admin, r, "https://public.example/rezept")
		w.WantStatus(out, 200)
		if w.JSON(out)["photo_url"] == nil {
			t.Fatalf("no photo: %s", w.Body(out))
		}
	})
}

func TestPhotoFromLinkReplacesOldFile(t *testing.T) {
	eachFetcher(t, func(t *testing.T, w *apitest.World) {
		w.Web.Add("https://public.example/pic.jpg", jpegType, apitest.JPEG(4032, 3024, 6, true))
		r := createRecipe(t, w, w.Admin, defaultTitle)
		first := photoName(w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType)))
		fromLink(w, w.Admin, r, "https://public.example/pic.jpg")
		if _, err := os.Stat(filepath.Join(photosDir(w), first)); !os.IsNotExist(err) {
			t.Errorf("the old photo is still there: %v", err)
		}
	})
}

// The fake web has no rules of its own: the refusal is the fetcher's.
func TestPhotoLinkIntoHomeNetworkRefused(t *testing.T) {
	w := apitest.New(t, apitest.WithRealFetcher())
	r := createRecipe(t, w, w.Admin, defaultTitle)
	for _, link := range []string{"http://192.168.1.1/x.jpg", "http://nas.local/x.jpg"} {
		w.WantError(fromLink(w, w.Admin, r, link), 400, "photo_link_failed")
	}
	if got := w.Web.Links(); len(got) != 0 {
		t.Fatalf("opened %v", got)
	}
	// A picture that redirects into the home network, and a page whose picture is there
	w.Internet.Add("public.example", "/pic.jpg", fetchtest.Response{Status: 302, Header: map[string]string{"Location": "http://192.168.1.1/x.jpg"}})
	w.Web.Add("https://public.example/rezept", htmlType, []byte(`<meta property="og:image" content="http://nas.local/dish.jpg">`))
	for _, link := range []string{"https://public.example/pic.jpg", "https://public.example/rezept"} {
		w.WantError(fromLink(w, w.Admin, r, link), 400, "photo_link_failed")
	}
	if got := w.Web.Links(); len(got) != 2 {
		t.Fatalf("opened %v", got)
	}
}

func TestPhotoLinkWithoutAPicture(t *testing.T) {
	eachFetcher(t, func(t *testing.T, w *apitest.World) {
		w.Web.Add("https://public.example/text", htmlType, []byte("<html><body>Nur Text</body></html>"))
		r := createRecipe(t, w, w.Admin, defaultTitle)
		for _, link := range []string{"https://public.example/text", "https://public.example/missing.jpg"} {
			w.WantError(fromLink(w, w.Admin, r, link), 400, "photo_link_failed")
		}
		if got := w.JSON(w.Get(idPath(r, ""), w.Admin))["photo_url"]; got != nil {
			t.Fatalf("photo_url = %v", got)
		}
	})
}

func TestPhotoLinkMustBeAWebLink(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	w.WantStatus(fromLink(w, w.Admin, r, "file:///etc/passwd"), 422)
	if got := w.Web.Links(); len(got) != 0 {
		t.Fatalf("opened %v", got)
	}
}

// test_photo_link_into_home_network_refused is not here: the refusal of addresses in the home network is the fetch's
// (Task 4: TestRedirectIntoHomeNetwork and test_fetch.py); the fake web has no addresses.

func TestHugePictureRefused(t *testing.T) {
	// A small file that decodes into a giant picture (a decompression bomb) is refused, not decoded
	bomb := apitest.BombPNG(12000, 12000)
	if _, err := photos.Downscale(t.Context(), bomb, photos.MaxSide, photos.Quality); err != photos.ErrUnreadable {
		t.Fatalf("err = %v", err)
	}
}

func TestBigPhonePhotosStillFit(t *testing.T) {
	// A 48 MP iPhone photo (8064 x 6048) is a normal upload, not a bomb
	if photos.MaxPixels < 8064*6048 {
		t.Fatalf("MaxPixels = %d", photos.MaxPixels)
	}
}

// Performance review (2026-11-08): recipe cards load a small version, not the 1600 px photo

func TestACardGetsASmallVersionOfThePhoto(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	url := w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType))["photo_url"].(string)
	full := w.Get(url, nil)
	card := w.Get(url+"?size=card", nil)
	w.WantStatus(card, 200)
	if card.Header.Get("Content-Type") != jpegType {
		t.Errorf("Content-Type = %q", card.Header.Get("Content-Type"))
	}
	cardBody := w.Body(card)
	if width, height := sizeOf(t, cardBody); max(width, height) != photos.CardSide {
		t.Errorf("card %dx%d", width, height)
	}
	if len(cardBody) >= len(w.Body(full))/3 {
		t.Errorf("card %d bytes, photo %d", len(cardBody), len(w.Body(full)))
	}
	if !strings.Contains(card.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("Cache-Control = %q", card.Header.Get("Cache-Control"))
	}
	// Made once, then served from the file
	if again := w.Body(w.Get(url+"?size=card", nil)); !bytes.Equal(again, cardBody) {
		t.Error("the card changed")
	}
}

func TestTheSmallVersionGoesWithThePhoto(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	url := w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType))["photo_url"].(string)
	w.Get(url+"?size=card", nil)
	w.Do("DELETE", idPath(r, "/photo"), nil, w.Admin)
	w.WantStatus(w.Get(url+"?size=card", nil), 404)
	if got := entries(t, filepath.Join(photosDir(w), "cards")); len(got) != 0 {
		t.Errorf("cards left: %v", got)
	}
}

func TestOnlyKnownSizes(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	url := w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType))["photo_url"].(string)
	w.WantStatus(w.Get(url+"?size=huge", nil), 422)
	w.WantStatus(w.Get("/api/photos/"+strings.Repeat("0", 32)+".jpg?size=card", nil), 404)
}

// A file that can't be decoded (cut off on copying, say): the card shows what the browser makes of the photo, as before,
// and nothing is retried or left behind.
func TestAPhotoTooDamagedForACardIsShownWhole(t *testing.T) {
	w := apitest.New(t)
	folder := photosDir(w)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	name := strings.Repeat("a", 32) + ".jpg"
	damaged := []byte("\xff\xd8 not really a jpeg")
	if err := os.WriteFile(filepath.Join(folder, name), damaged, 0o644); err != nil {
		t.Fatal(err)
	}
	card := w.Get("/api/photos/"+name+"?size=card", nil)
	w.WantStatus(card, 200)
	if !bytes.Equal(w.Body(card), damaged) {
		t.Error("the card is not the file")
	}
	if got := entries(t, filepath.Join(folder, "cards")); len(got) != 0 {
		t.Errorf("cards left: %v", got)
	}
}

// The photos' headers are Starlette's FileResponse's: byte for byte what Python's answered for the same file (checked
// with the Python backend: cache-control, content-type, accept-ranges, content-length, last-modified, etag).
func TestPhotoCaching(t *testing.T) {
	w := apitest.New(t)
	r := createRecipe(t, w, w.Admin, defaultTitle)
	url := w.JSON(upload(w, w.Admin, r, apitest.JPEG(4032, 3024, 6, true), "x.jpg", jpegType))["photo_url"].(string)
	name := strings.TrimPrefix(url, "/api/photos/")
	for _, c := range []struct{ query, file string }{
		{"", filepath.Join(photosDir(w), name)}, {"?size=card", filepath.Join(photosDir(w), "cards", name)},
	} {
		response := w.Get(url+c.query, nil)
		w.WantStatus(response, 200)
		body := w.Body(response)
		info, err := os.Stat(c.file)
		if err != nil {
			t.Fatal(err)
		}
		// Starlette: md5 of "<st_mtime as Python prints it>-<size>"
		mtime := float64(info.ModTime().Unix()) + float64(info.ModTime().Nanosecond())*1e-9
		sum := md5.Sum([]byte(stored.Float(mtime, 64) + "-" + strconv.FormatInt(info.Size(), 10)))
		want := map[string]string{
			"Cache-Control":  "public, max-age=31536000, immutable",
			"Content-Type":   "image/jpeg",
			"Accept-Ranges":  "bytes",
			"Content-Length": strconv.Itoa(len(body)),
			"Last-Modified":  info.ModTime().UTC().Format(http.TimeFormat),
			"Etag":           `"` + hex.EncodeToString(sum[:]) + `"`,
		}
		for header, value := range want {
			if got := response.Header.Get(header); got != value {
				t.Errorf("%s%s: %s = %q, want %q", url, c.query, header, got, value)
			}
		}
		if len(response.Header) != len(want) {
			t.Errorf("%s: headers %v", c.query, response.Header)
		}
		// Browsers ask again with the tag, and are told nothing changed
		again := w.Send("GET", url+c.query, nil, apitest.Headers{"If-None-Match": want["Etag"]})
		w.WantStatus(again, http.StatusNotModified)
	}
}

// More uploads in the queue for the picture slot than it takes are answered 503 busy, and nothing is stored.
func TestUploadsBeyondTheQueueAreAnswered503(t *testing.T) {
	w := apitest.New(t)
	recipe := createRecipe(t, w, w.Admin, defaultTitle)
	defer photos.LimitQueue(0)()
	res := upload(w, w.Admin, recipe, apitest.JPEG(400, 300, 0, false), "a.jpg", jpegType)
	w.WantError(res, 503, "busy")
	if got := entries(t, photosDir(w)); len(got) != 0 {
		t.Fatalf("files = %v", got)
	}
}
