package api_test

// tests/test_inbox.py, tests/test_paste_text.py and tests/test_scan.py.

import (
	"bytes"
	"image"
	_ "image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail/mailtest"
)

func ids(items []map[string]any) []int64 {
	out := []int64{}
	for _, i := range items {
		out = append(out, int64(i["id"].(float64)))
	}
	return out
}

func TestChildSeesOwnItemsOnlyAndCannotDiscard(t *testing.T) {
	w := inboxWorld(t)
	lena := w.Child("Lena")
	mine := mailFrom(t, w, lena, "lena@x.ch", mailtest.Mail{})
	mailFrom(t, w, w.Admin, "papa@x.ch", mailtest.Mail{})
	if got := ids(w.List(w.Get("/api/inbox", lena))); len(got) != 1 || got[0] != mine {
		t.Fatalf("%v", got)
	}
	if n := len(w.List(w.Get("/api/inbox", w.Admin))); n != 2 {
		t.Fatalf("%d", n)
	}
	if got := w.JSON(w.Get("/api/inbox/count", lena)); got["waiting"] != 1.0 || len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if got := w.JSON(w.Get("/api/inbox/count", w.Admin)); got["waiting"] != 2.0 {
		t.Fatalf("%v", got)
	}
	w.WantStatus(w.Do(http.MethodDelete, itemPath(mine, ""), nil, lena), http.StatusForbidden)
}

func TestDiscardRemovesFile(t *testing.T) {
	w := inboxWorld(t)
	item := mailFrom(t, w, w.Admin, "papa@x.ch", mailtest.Mail{Images: []mailtest.File{{Name: "a.png", Data: mailtest.Sized(1200, 800)}}})
	w.WantStatus(w.Get(itemPath(item, "/attachments/0/thumb"), w.Admin), http.StatusOK)
	w.WantStatus(w.Do(http.MethodDelete, itemPath(item, ""), nil, w.Admin), http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(w.DataDir, "inbox", itoa(item)+".eml")); err == nil {
		t.Fatal("the mail's file is still there")
	}
	if m, _ := filepath.Glob(filepath.Join(w.DataDir, "inbox", "thumbs", itoa(item)+"-*.jpg")); len(m) != 0 {
		t.Fatalf("thumbnails left: %v", m)
	}
	if got := w.List(w.Get("/api/inbox", w.Admin)); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	w.WantError(w.Do(http.MethodDelete, itemPath(item, ""), nil, w.Admin), http.StatusNotFound, "item_not_found")
}

func TestChildPastedLinkWaits(t *testing.T) {
	w := inboxWorld(t)
	kid := w.Child("Lena")
	r := w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": "https://www.swissmilk.ch/de/rezepte/x/"}, kid)
	w.WantStatus(r, http.StatusCreated)
	item := w.JSON(r)
	if item["kind"] != "url" || item["status"] != "waiting" || item["subject"] != "www.swissmilk.ch" {
		t.Fatalf("%v", item)
	}
	// No import was started for it
	w.Importer.Wait()
	if got := getItem(w, kid, int64(item["id"].(float64)))["status"]; got != "waiting" {
		t.Fatalf("status %v", got)
	}
}

func TestParentPastedLinkStartsAtOnce(t *testing.T) {
	w := inboxWorld(t)
	item := w.JSON(w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": "https://fooby.ch/r/1"}, w.Admin))
	if item["status"] != "processing" {
		t.Fatalf("%v", item)
	}
	// The import was started: it ends (the page isn't there)
	if got := finished(w, w.Admin, int64(item["id"].(float64))); got["status"] != "failed" || got["error"] != "nothing_found" {
		t.Fatalf("%v", got)
	}
}

func TestOnlyWebLinks(t *testing.T) {
	w := inboxWorld(t)
	for _, link := range []string{"javascript:alert(1)", "http://[x"} {
		r := w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": link}, w.Admin)
		if r.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(w.Body(r)), "not_a_web_link") {
			t.Fatalf("%s: %d %s", link, r.StatusCode, w.Body(r))
		}
	}
}

func imageMail(t *testing.T, w *apitest.World) int64 {
	return mailFrom(t, w, w.Admin, "papa@x.ch", mailtest.Mail{
		Images: []mailtest.File{{Name: "a.png", Data: mailtest.Sized(1200, 800)}},
		Files:  []mailtest.File{{Name: "r.pdf", Data: []byte("%PDF-1"), Type: "application/pdf"}},
	})
}

func TestAttachmentAndThumbnail(t *testing.T) {
	w := inboxWorld(t)
	item := imageMail(t, w)
	full := w.Get(itemPath(item, "/attachments/0"), w.Admin)
	if full.StatusCode != 200 || full.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("%d %s", full.StatusCode, full.Header)
	}
	thumb := w.Get(itemPath(item, "/attachments/0/thumb"), w.Admin)
	w.WantStatus(thumb, 200)
	config, format, err := image.DecodeConfig(bytes.NewReader(w.Body(thumb)))
	if err != nil || format != "jpeg" || max(config.Width, config.Height) > 320 {
		t.Fatalf("%v %s %v", config, format, err)
	}
	if thumb.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatal(thumb.Header)
	}
	// The second time it is the cached file
	w.WantStatus(w.Get(itemPath(item, "/attachments/0/thumb"), w.Admin), 200)
	w.WantError(w.Get(itemPath(item, "/attachments/1"), w.Admin), http.StatusNotFound, "attachment_not_found")
	w.WantError(w.Get(itemPath(item, "/attachments/-1"), w.Admin), http.StatusNotFound, "attachment_not_found")
	w.WantError(w.Get(itemPath(item, "/attachments/9/thumb"), w.Admin), http.StatusNotFound, "attachment_not_found")
}

func TestOtherChildsAttachmentHidden(t *testing.T) {
	w := inboxWorld(t)
	item := imageMail(t, w)
	kid := w.Child("Lena")
	w.WantStatus(w.Get(itemPath(item, "/attachments/0/thumb"), kid), http.StatusNotFound)
}

func TestRawMailForParents(t *testing.T) {
	w := inboxWorld(t)
	item := imageMail(t, w)
	raw := w.Get(itemPath(item, "/raw"), w.Admin)
	w.WantStatus(raw, 200)
	if !strings.HasPrefix(raw.Header.Get("Content-Type"), "message/rfc822") || !bytes.Contains(w.Body(raw), []byte("Subject: Rezept")) {
		t.Fatalf("%v %q", raw.Header, w.Body(raw)[:80])
	}
	if d := raw.Header.Get("Content-Disposition"); d != `attachment; filename="rezept-`+itoa(item)+`.eml"` {
		t.Fatal(d)
	}
	w.WantStatus(w.Get(itemPath(item, "/raw"), w.Child("Lena")), http.StatusForbidden)
}

func TestParentLinkRecordsWhenProcessingBegan(t *testing.T) {
	w := inboxWorld(t)
	item := w.JSON(w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": "https://fooby.ch/r/2"}, w.Admin))
	w.Importer.Wait()
	// The import has ended by now; what the row recorded when it began is what the answer's status came from
	if item["status"] != "processing" {
		t.Fatalf("%v", item)
	}
}

func TestMalformedPastedLink(t *testing.T) {
	w := inboxWorld(t)
	r := w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": "http://[x"}, w.Admin)
	if r.StatusCode != 422 || !strings.Contains(string(w.Body(r)), "not_a_web_link") {
		t.Fatal(r.StatusCode)
	}
}

func TestSVGAttachmentNotServed(t *testing.T) {
	w := inboxWorld(t)
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	item := mailFrom(t, w, w.Admin, "papa@x.ch", mailtest.Mail{Files: []mailtest.File{{Name: "x.svg", Data: svg, Type: "image/svg+xml"}}})
	w.WantStatus(w.Get(itemPath(item, "/attachments/0"), w.Admin), http.StatusNotFound)
}

func TestSameSwissmilkRecipeTakenOverOnce(t *testing.T) {
	w := inboxWorld(t)
	gratin := "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"
	kid := w.Child("Lena")
	post := func(link string) map[string]any {
		return w.JSON(w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": link}, kid))
	}
	first := post(gratin)
	// A double tap, or the French page of the same recipe
	again := post(gratin)
	french := post("https://www.swissmilk.ch/fr/recettes-idees/recettes/LM_div_0812_03/gratin/")
	if again["id"] != first["id"] || french["id"] != first["id"] {
		t.Fatalf("%v %v %v", first, again, french)
	}
	var n int
	if err := w.DB.QueryRow(`SELECT count(*) FROM inbox_items WHERE kind = 'url'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}

// tests/test_paste_text.py

const caption = `Craving fudgy brownies without the guilt?
🥣 Ingredients:
• 3 ripe bananas (peeled)
• 1/4 cup natural peanut butter
• 3 tbsp cocoa powder
⏰ Bake: 180°C (350°F) for 18–20 mins.
See https://example.com/other-recipe for more`

const reel = "https://www.facebook.com/reel/2350975632311568"

func postText(w *apitest.World, as *apitest.Person, body map[string]any) *http.Response {
	return w.Do(http.MethodPost, "/api/inbox/texts", body, as)
}

func TestParentTextIsReadAtOnce(t *testing.T) {
	w, _ := importWorld(t)
	r := postText(w, w.Admin, map[string]any{"text": caption, "url": reel})
	w.WantStatus(r, http.StatusCreated)
	item := w.JSON(r)
	if item["kind"] != "text" || item["status"] != "processing" || item["user_name"] != "Admin" ||
		item["subject"] != "Craving fudgy brownies without the guilt?" || item["url"] != reel ||
		len(item["attachments"].([]any)) != 0 {
		t.Fatalf("%v", item)
	}
	w.Importer.Wait()
	if detail := getItem(w, w.Admin, int64(item["id"].(float64))); detail["text"] != caption {
		t.Fatalf("%q", detail["text"])
	}
}

func TestChildTextWaitsForAParent(t *testing.T) {
	w, rec := importWorld(t)
	child := w.Child("Lena")
	item := w.JSON(postText(w, child, map[string]any{"text": "  Brownies\n3 Bananen  ", "url": ""}))
	if item["status"] != "waiting" || item["url"] != nil || item["subject"] != "Brownies" {
		t.Fatalf("%v", item)
	}
	w.Importer.Wait()
	if rec.count() != 0 {
		t.Fatal("the AI was asked for a child's text")
	}
}

func TestTextIsChecked(t *testing.T) {
	w, _ := importWorld(t)
	for _, body := range []map[string]any{
		{"text": "   "}, {"text": strings.Repeat("x", 20_001)}, {"text": "Brownies", "url": "javascript:alert(1)"}, {},
	} {
		if r := postText(w, w.Admin, body); r.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", body, r.StatusCode)
		}
	}
	if got := w.List(w.Get("/api/inbox", w.Admin)); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestTextNeedsLogin(t *testing.T) {
	w, _ := importWorld(t)
	w.WantStatus(postText(w, nil, map[string]any{"text": "Brownies"}), http.StatusUnauthorized)
}

func TestSubjectIsTheFirstLineAsWritten(t *testing.T) {
	w, _ := importWorld(t)
	long := "🍫 " + strings.Repeat("Brownies ", 30)
	item := w.JSON(postText(w, w.Admin, map[string]any{"text": "\n\n" + long + "\nmore"}))
	if want := []rune(strings.TrimSpace(long))[:120]; item["subject"] != string(want) {
		t.Fatalf("%q", item["subject"])
	}
	tricky := w.JSON(postText(w, w.Admin, map[string]any{"text": "=?utf-8?q?Hacked?= real"}))
	if tricky["subject"] != "=?utf-8?q?Hacked?= real" {
		t.Fatalf("%q", tricky["subject"])
	}
	w.Importer.Wait()
}

func TestBlankLinkIsNoLink(t *testing.T) {
	w, _ := importWorld(t)
	item := w.JSON(postText(w, w.Admin, map[string]any{"text": "Brownies", "url": "   "}))
	if item["url"] != nil {
		t.Fatalf("%v", item)
	}
	w.Importer.Wait()
}

func TestItemStillOpensWithoutItsFile(t *testing.T) {
	w := inboxWorld(t)
	kid := w.Child("Lena")
	// A child's text waits: nothing reads its file but the page that opens it
	item := w.JSON(postText(w, kid, map[string]any{"text": "Brownies"}))
	id := int64(item["id"].(float64))
	if err := os.Remove(filepath.Join(w.DataDir, "inbox", itoa(id)+".eml")); err != nil {
		t.Fatal(err)
	}
	r := w.Get(itemPath(id, ""), w.Admin)
	w.WantStatus(r, 200)
	if got := w.JSON(r)["text"]; got != nil {
		t.Fatalf("%v", got)
	}
}

// tests/test_scan.py

type pic struct {
	name, kind string
	data       []byte
}

func png(name string, w, h int) pic { return pic{name, "image/png", mailtest.Sized(w, h)} }

func postScan(w *apitest.World, headers apitest.Headers, pics ...pic) *http.Response {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, p := range pics {
		part, _ := form.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {`form-data; name="files"; filename="` + p.name + `"`}, "Content-Type": {p.kind},
		})
		part.Write(p.data)
	}
	form.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/inbox/scans", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return w.Serve(req)
}

func TestParentScanIsReadAtOnce(t *testing.T) {
	w, _ := importWorld(t)
	r := postScan(w, w.Admin.Headers(), png("1.png", 1200, 800), png("2.png", 1200, 800))
	w.WantStatus(r, http.StatusCreated)
	item := w.JSON(r)
	atts := item["attachments"].([]any)
	if item["kind"] != "scan" || item["status"] != "processing" || item["user_name"] != "Admin" || len(atts) != 2 ||
		atts[0].(map[string]any)["type"] != "image/png" || atts[1].(map[string]any)["type"] != "image/png" {
		t.Fatalf("%v", item)
	}
	if !strings.HasPrefix(item["subject"].(string), "Scan ") {
		t.Fatalf("%v", item["subject"])
	}
	id := int64(item["id"].(float64))
	w.WantStatus(w.Get(itemPath(id, "/attachments/1/thumb"), w.Admin), http.StatusOK)
	// Started: it ends as a draft
	if got := finished(w, w.Admin, id); got["status"] != "draft" {
		t.Fatalf("%v", got)
	}
}

func TestChildScanWaitsForAParent(t *testing.T) {
	w, rec := importWorld(t)
	child := w.Child("Lena")
	item := w.JSON(postScan(w, child.Headers(), png("1.png", 1200, 800)))
	if item["status"] != "waiting" {
		t.Fatalf("%v", item)
	}
	w.Importer.Wait()
	if rec.count() != 0 {
		t.Fatal("started")
	}
	if got := ids(w.List(w.Get("/api/inbox", child))); len(got) != 1 || got[0] != int64(item["id"].(float64)) {
		t.Fatalf("%v", got)
	}
}

func TestScanTakesPicturesOnly(t *testing.T) {
	w, _ := importWorld(t)
	for _, bad := range []pic{{"r.pdf", "application/pdf", []byte("%PDF-1")}, {"x.svg", "image/svg+xml", []byte("<svg/>")}} {
		w.WantError(postScan(w, w.Admin.Headers(), png("1.png", 1200, 800), bad), http.StatusBadRequest, "scan_not_image")
	}
	if got := w.List(w.Get("/api/inbox", w.Admin)); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestScanNeedsOneToTenPictures(t *testing.T) {
	w, _ := importWorld(t)
	w.WantStatus(postScan(w, w.Admin.Headers()), http.StatusUnprocessableEntity)
	var many []pic
	for n := range 11 {
		many = append(many, png(itoa(int64(n))+".png", 20, 20))
	}
	w.WantError(postScan(w, w.Admin.Headers(), many...), http.StatusBadRequest, "scan_too_many")
}

func TestScanTooLarge(t *testing.T) {
	w, _ := importWorld(t)
	big := pic{"1.png", "image/png", bytes.Repeat([]byte{1}, 25*1024*1024+1)}
	w.WantError(postScan(w, w.Admin.Headers(), big), http.StatusRequestEntityTooLarge, "scan_too_big")
	// Together, not only each
	half := pic{"1.png", "image/png", bytes.Repeat([]byte{1}, 14*1024*1024)}
	w.WantError(postScan(w, w.Admin.Headers(), half, half), http.StatusRequestEntityTooLarge, "scan_too_big")
}

func TestScanNeedsLogin(t *testing.T) {
	w, _ := importWorld(t)
	w.WantStatus(postScan(w, nil, png("1.png", 1200, 800)), http.StatusUnauthorized)
}
