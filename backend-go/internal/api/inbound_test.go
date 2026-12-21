package api_test

// tests/test_inbound.py, and the inbound half of tests/test_hub_login.py's removed-address test.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail/mailtest"
)

func TestOffWithoutSecret(t *testing.T) {
	w := apitest.New(t)
	r := inbound(w, mailtest.Build(mailtest.Mail{}), "x")
	w.WantError(r, http.StatusServiceUnavailable, "inbound_off")
}

func TestWrongSecret(t *testing.T) {
	w := inboxWorld(t)
	w.WantError(inbound(w, mailtest.Build(mailtest.Mail{}), "nope"), http.StatusUnauthorized, "inbound_wrong_secret")
}

// A missing secret, a wrong one of the right length and a right one with more after it are all refused; with no
// INBOUND_SECRET set every mail is, whatever it carries.
func TestInboundSecret(t *testing.T) {
	w := inboxWorld(t)
	w.ConfirmEmail(w.Admin, "papa@example.ch")
	raw := mailtest.Build(mailtest.Mail{})
	for name, secret := range map[string]string{
		"missing": "", "wrong": "nope", "right length": strings.Repeat("x", len(inboundSecret)), "longer": inboundSecret + "x",
		"shorter": inboundSecret[:len(inboundSecret)-1],
	} {
		if r := inbound(w, raw, secret); r.StatusCode != http.StatusUnauthorized || w.Detail(r) != "inbound_wrong_secret" {
			t.Errorf("%s: %d %s", name, r.StatusCode, w.Body(r))
		}
	}
	// No header at all
	r := w.SendRaw(http.MethodPost, "/api/inbound", string(raw), apitest.Headers{"Content-Type": "message/rfc822"})
	w.WantError(r, http.StatusUnauthorized, "inbound_wrong_secret")
	w.WantStatus(inbound(w, raw, inboundSecret), http.StatusOK)

	// An empty secret switches the mails off: even an empty header is no way in
	off := apitest.New(t)
	for _, secret := range []string{"", "x", inboundSecret} {
		off.WantError(inbound(off, raw, secret), http.StatusServiceUnavailable, "inbound_off")
	}
}

func TestUnknownSenderRefusedAndNothingStored(t *testing.T) {
	w := inboxWorld(t)
	w.WantError(inbound(w, mailtest.Build(mailtest.Mail{From: "stranger@example.com"}), inboundSecret), http.StatusForbidden, "inbound_sender_unknown")
	if got := w.List(w.Get("/api/inbox", w.Admin)); len(got) != 0 {
		t.Fatalf("inbox: %v", got)
	}
	if entries, err := os.ReadDir(filepath.Join(w.DataDir, "inbox")); err == nil && len(entries) > 0 {
		t.Fatalf("files: %v", entries)
	}
}

func TestRegisteredSenderStored(t *testing.T) {
	w := inboxWorld(t)
	w.ConfirmEmail(w.Admin, "Papa@Example.ch")
	r := inbound(w, mailtest.Build(mailtest.Mail{Images: []mailtest.File{{Name: "a.png", Data: mailtest.Default()}}}), inboundSecret)
	w.WantStatus(r, http.StatusOK)
	got := w.JSON(r)
	id := int64(got["id"].(float64))
	if got["status"] != "stored" {
		t.Fatal(got)
	}
	if info, err := os.Stat(filepath.Join(w.DataDir, "inbox", itoa(id)+".eml")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the mail's file: %v", err)
	}
	item := w.List(w.Get("/api/inbox", w.Admin))[0]
	if item["kind"] != "mail" || item["status"] != "waiting" || item["user_name"] != "Admin" || item["subject"] != "Rezept" ||
		item["attachments"].([]any)[0].(map[string]any)["name"] != "a.png" {
		t.Fatalf("%v", item)
	}
}

func TestDuplicateMessageID(t *testing.T) {
	w := inboxWorld(t)
	w.ConfirmEmail(w.Admin, "papa@example.ch")
	raw := mailtest.Build(mailtest.Mail{MessageID: "<same@x>"})
	if got := w.JSON(inbound(w, raw, inboundSecret))["status"]; got != "stored" {
		t.Fatal(got)
	}
	if got := w.JSON(inbound(w, raw, inboundSecret))["status"]; got != "duplicate" {
		t.Fatal(got)
	}
	if n := len(w.List(w.Get("/api/inbox", w.Admin))); n != 1 {
		t.Fatalf("%d items", n)
	}
}

// Over 25 MiB is refused by its Content-Length, or, with none (chunked), while it is read.
func TestTooBig(t *testing.T) {
	w := inboxWorld(t)
	w.ConfirmEmail(w.Admin, "papa@example.ch")
	big := strings.Repeat("x", 25*1024*1024+1)
	w.WantError(inbound(w, []byte(big), inboundSecret), http.StatusRequestEntityTooLarge, "inbound_too_big")
	req := newChunked(big)
	req.Header.Set("X-Inbound-Secret", inboundSecret)
	r := w.Serve(req)
	w.WantError(r, http.StatusRequestEntityTooLarge, "inbound_too_big")
	// The limit itself is fine
	ok := mailtest.Build(mailtest.Mail{})
	w.WantStatus(inbound(w, ok, inboundSecret), http.StatusOK)
	if n := len(w.List(w.Get("/api/inbox", w.Admin))); n != 1 {
		t.Fatalf("%d items", n)
	}
}

func TestMailOfAChildBelongsToTheChild(t *testing.T) {
	w := inboxWorld(t)
	lena := w.Child("Lena")
	mailFrom(t, w, lena, "lena@example.ch", mailtest.Mail{})
	if got := w.List(w.Get("/api/inbox", w.Admin))[0]["user_name"]; got != "Lena" {
		t.Fatal(got)
	}
}

// Confirmed in the hub, but the planner's tile doesn't share the addresses: the planner knows none.
func TestAnAddressTheHubDoesNotShareIsRefused(t *testing.T) {
	w := inboxWorld(t)
	w.ConfirmEmail(w.Admin, "papa@example.ch")
	w.Hub.ShareEmails(false)
	w.Client.Forget(nil)
	w.People.Forget()
	w.Login(w.Admin)
	w.WantError(inbound(w, mailtest.Build(mailtest.Mail{}), inboundSecret), http.StatusForbidden, "inbound_sender_unknown")
}

// Whose would it be? Neither: the hub should know each address once.
func TestAnAddressTwoPeopleHaveIsRefused(t *testing.T) {
	w := inboxWorld(t)
	lena := w.Child("Lena")
	w.ConfirmEmail(w.Admin, "family@example.ch")
	w.ConfirmEmail(lena, "family@example.ch")
	w.WantError(inbound(w, mailtest.Build(mailtest.Mail{From: "family@example.ch"}), inboundSecret), http.StatusForbidden, "inbound_sender_unknown")
}

func TestAPersonTheHubNoLongerListsSendsNothing(t *testing.T) {
	w := inboxWorld(t)
	lena := w.Child("Lena")
	w.ConfirmEmail(lena, "lena@example.ch")
	w.RemoveFromHub(lena)
	w.Client.Forget(nil)
	w.People.Forget()
	w.Login(w.Admin)
	r := inbound(w, mailtest.Build(mailtest.Mail{From: "lena@example.ch"}), inboundSecret)
	w.WantStatus(r, http.StatusForbidden)
}

// tests/test_hub_login.py: test_mail_from_a_removed_persons_address_refused
func TestMailFromARemovedPersonsAddressRefused(t *testing.T) {
	w := inboxWorld(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	w.ConfirmEmail(lena, "lena@example.ch")
	w.RemoveFromHub(lena)
	w.Get("/api/users", w.Admin)
	w.WantError(inbound(w, mailtest.Build(mailtest.Mail{From: "lena@example.ch"}), inboundSecret), http.StatusForbidden, "inbound_sender_unknown")
}

func TestThePersonAndTheFamilySeeTheHubsAddress(t *testing.T) {
	w := inboxWorld(t)
	lena := w.Child("Lena")
	w.ConfirmEmail(lena, "Lena@Example.ch")
	if got := w.JSON(w.Get("/api/me", lena))["email"]; got != "lena@example.ch" {
		t.Fatal(got)
	}
	people := map[string]any{}
	for _, u := range w.List(w.Get("/api/users", w.Admin)) {
		people[u["name"].(string)] = u["email"]
	}
	if len(people) != 2 || people["Admin"] != nil || people["Lena"] != "lena@example.ch" {
		t.Fatalf("%v", people)
	}
}

func TestAddressesAreNoLongerTypedIn(t *testing.T) {
	w := inboxWorld(t)
	r := w.Do(http.MethodPost, "/api/emails", map[string]any{"address": "x@example.ch"}, w.Admin)
	if r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusMethodNotAllowed {
		t.Fatal(r.StatusCode)
	}
}

// Hidden with their data, but their address isn't the hub's to share any more.
func TestAPersonTheHubNoLongerListsKeepsNoAddress(t *testing.T) {
	w := inboxWorld(t)
	lena := w.Child("Lena")
	w.ConfirmEmail(lena, "lena@example.ch")
	w.RemoveFromHub(lena)
	w.Client.Forget(nil)
	w.People.Forget()
	w.Login(w.Admin)
	removed := w.List(w.Get("/api/users/removed", w.Admin))
	if len(removed) != 1 || removed[0]["name"] != "Lena" || removed[0]["email"] != nil {
		t.Fatalf("%v", removed)
	}
}

// A mail arriving while a parent's import is fetching a link (a slow page) is stored at once: neither waits for the
// other, as the one database connection is never held across a fetch.
func TestMailArrivesDuringAnImport(t *testing.T) {
	w, _ := importWorld(t)
	w.ConfirmEmail(w.Admin, "papa@example.ch")
	release := make(chan struct{})
	reached := make(chan struct{}, 1)
	w.Internet.Dynamic("slow.example", func(string) fetchtest.Response {
		select {
		case reached <- struct{}{}:
		default:
		}
		<-release
		return fetchtest.Response{Header: map[string]string{"Content-Type": "text/html"}, Body: htmlFile(t, "no-recipe.html")}
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	r := w.Do(http.MethodPost, "/api/inbox/urls", map[string]any{"url": "https://slow.example/r"}, w.Admin)
	w.WantStatus(r, http.StatusCreated)
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the import never fetched")
	}
	started := time.Now()
	stored := inbound(w, mailtest.Build(mailtest.Mail{}), inboundSecret)
	if took := time.Since(started); took > time.Second {
		t.Fatalf("the mail waited %v for the import", took)
	}
	w.WantStatus(stored, http.StatusOK)
	if got := w.JSON(stored)["status"]; got != "stored" {
		t.Fatalf("%v", got)
	}
	// And the inbox shows both while the import is still waiting for its page
	if n := len(w.List(w.Get("/api/inbox", w.Admin))); n != 2 {
		t.Fatalf("%d items", n)
	}
	close(release)
	w.Importer.Wait()
}
