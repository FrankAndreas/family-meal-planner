package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail/mailtest"
)

const inboundSecret = "test-inbound-secret"

// inboxWorld is a world whose mail worker has a secret.
func inboxWorld(t *testing.T, more ...apitest.Option) *apitest.World {
	t.Helper()
	opts := append([]apitest.Option{apitest.WithSettings(func(s *config.Settings) { s.InboundSecret = inboundSecret })}, more...)
	return apitest.New(t, opts...)
}

// inbound posts a raw mail as the Cloudflare Email Worker does.
func inbound(w *apitest.World, raw []byte, secret string) *http.Response {
	return w.SendRaw(http.MethodPost, "/api/inbound", string(raw), apitest.Headers{"X-Inbound-Secret": secret, "Content-Type": "message/rfc822"})
}

// mailFrom stores a mail from the address the person confirmed in the hub, and answers its id.
func mailFrom(t *testing.T, w *apitest.World, p *apitest.Person, address string, mail mailtest.Mail) int64 {
	t.Helper()
	w.ConfirmEmail(p, address)
	mail.From = address
	r := inbound(w, mailtest.Build(mail), inboundSecret)
	w.WantStatus(r, http.StatusOK)
	return int64(w.JSON(r)["id"].(float64))
}

func itemPath(id int64, suffix string) string { return "/api/inbox/" + itoa(id) + suffix }

func getItem(w *apitest.World, as *apitest.Person, id int64) map[string]any {
	return w.JSON(w.Get(itemPath(id, ""), as))
}

func jpeg() []byte { return apitest.JPEG(800, 600, 0, false) }

// page puts a page on the fake internet.
func page(w *apitest.World, link, contentType string, body []byte) {
	u, err := url.Parse(link)
	if err != nil {
		panic(err)
	}
	w.Internet.Add(u.Hostname(), u.RequestURI(), fetchtest.Response{Header: map[string]string{"Content-Type": contentType}, Body: body})
}

func htmlFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "pages", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const goodAnswer = `{"title": "Mail-Risotto", "servings": 4, "ingredients": [{"amount": 300, "unit": "g", "name": "Reis", "note": ""}], "steps": ["Kochen"], "uncertain": ["300 g?"], "image_index": 1}`

// recorder is the AI of the import tests: it keeps what it was asked and answers with the next of its answers, else goodAnswer.
type recorder struct {
	mu      sync.Mutex
	calls   [][]ai.Part
	answers []func(content []ai.Part) (string, error)
	// answer, if set, answers every call
	answer func(content []ai.Part) (string, error)
}

func (r *recorder) Complete(_ context.Context, content []ai.Part) (ai.Answer, error) {
	r.mu.Lock()
	r.calls = append(r.calls, content)
	var next func([]ai.Part) (string, error)
	if len(r.answers) > 0 {
		next, r.answers = r.answers[0], r.answers[1:]
	} else {
		next = r.answer
	}
	r.mu.Unlock()
	text, err := goodAnswer, error(nil)
	if next != nil {
		text, err = next(content)
	}
	if err != nil {
		return ai.Answer{}, err
	}
	tokens := int64(99)
	return ai.Answer{Text: text, Tokens: &tokens}, nil
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *recorder) call(i int) []ai.Part {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[i]
}

func (r *recorder) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = nil
}

// importWorld is a world where imports run: the AI on, a recording AI, the real fetcher on a fake internet.
func importWorld(t *testing.T, more ...apitest.Option) (*apitest.World, *recorder) {
	t.Helper()
	rec := &recorder{}
	opts := append([]apitest.Option{apitest.WithAIOn(0), apitest.WithAI(ai.Service{C: rec}), apitest.WithRealFetcher()}, more...)
	return inboxWorld(t, opts...), rec
}

// finished waits for the imports and reads the item.
func finished(w *apitest.World, as *apitest.Person, id int64) map[string]any {
	w.Importer.Wait()
	return getItem(w, as, id)
}

// insertItem puts an item in the database as it was: processing since `since` if it is.
func insertItem(w *apitest.World, kind, status string, user int64, url string, since time.Time) int64 {
	var processing any
	if !since.IsZero() {
		processing = stored.Time{Time: since}
	}
	w.Exec(`INSERT INTO inbox_items (kind, status, user_id, from_addr, subject, url, received_at, attachments, size, processing_since)
		VALUES (?, ?, ?, '', 'old', ?, ?, '[]', 0, ?)`, kind, status, user, url, stored.Time{Time: w.Clock.Now()}, processing)
	var id int64
	if err := w.DB.QueryRow(`SELECT max(id) FROM inbox_items`).Scan(&id); err != nil {
		panic(err)
	}
	return id
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// newChunked is a request whose body has no known length.
func newChunked(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/inbound", io.NopCloser(strings.NewReader(body)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "message/rfc822")
	return req
}
