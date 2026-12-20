package people_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

func refresh(t *testing.T, w *apitest.World, force bool) {
	t.Helper()
	if _, err := w.People.Refresh(context.Background(), hub.Login{Token: fakehub.Token(apitest.Admin)}, force); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, w *apitest.World) map[int64]string {
	t.Helper()
	rows, err := w.DB.Query("SELECT id, name FROM users")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		found[id] = name
	}
	return found
}

// Names are unique here too: names swapped in the hub step aside for each other.
func TestNamesSwappedInTheHub(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	anna, berta := w.Child("Anna"), w.Child("Berta")
	hubAnna, _ := w.Hub.Person("Anna")
	hubBerta, _ := w.Hub.Person("Berta")
	w.Hub.Edit("Anna", func(p *hub.Person) { p.Name = "Berta" })
	w.Hub.Edit("Berta", func(p *hub.Person) { p.Name = "Anna" })
	// The fake keys its people by name: put them back under the new ones
	w.Hub.Drop("Anna")
	w.Hub.Drop("Berta")
	w.Hub.Add("Berta", "CHILD", fakehub.ID(hubAnna.ID))
	w.Hub.Add("Anna", "CHILD", fakehub.ID(hubBerta.ID))
	refresh(t, w, true)
	got := names(t, w)
	if got[anna.ID] != "Berta" || got[berta.ID] != "Anna" {
		t.Fatalf("names = %v", got)
	}
}

// A hidden person's name taken by someone new: the hidden row steps aside, the new person keeps the name.
func TestAHiddenPersonsNameTakenBySomeoneNew(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	w.RemoveFromHub(lena)
	refresh(t, w, true)
	w.Hub.Drop("Lena")
	w.Hub.Add("Lena", "PARENT")
	refresh(t, w, true)
	got := names(t, w)
	if got[lena.ID] != "Lena (2)" {
		t.Fatalf("the hidden row = %q (all: %v)", got[lena.ID], got)
	}
	var n int
	if err := w.DB.QueryRow("SELECT count(*) FROM users WHERE name = 'Lena' AND is_active").Scan(&n); err != nil || n != 1 {
		t.Fatalf("active Lenas: %d, %v", n, err)
	}
	var key string
	if err := w.DB.QueryRow("SELECT name_key FROM users WHERE id = ?", lena.ID).Scan(&key); err != nil || key != "lena (2)" {
		t.Fatalf("name_key = %q, %v", key, err)
	}
}

// The hub's address is stored when the hub shares it, stripped and in lower case; never when it doesn't.
func TestTheAddressIsStoredOnlyWhenShared(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")
	address := func() (found *string) {
		t.Helper()
		if err := w.DB.QueryRow("SELECT email FROM users WHERE id = ?", lena.ID).Scan(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	w.Hub.Edit("Lena", func(p *hub.Person) { p.Email = "Lena@Example.CH" })
	refresh(t, w, true)
	if address() != nil {
		t.Fatal("an address the hub doesn't share was stored")
	}
	w.Hub.ShareEmails(true)
	refresh(t, w, true)
	if got := address(); got == nil || *got != "lena@example.ch" {
		t.Fatalf("address = %v", got)
	}
	// Shared, and the person has none: none
	w.Hub.Edit("Lena", func(p *hub.Person) { p.Email = "" })
	refresh(t, w, true)
	if address() != nil {
		t.Fatal("an address the hub no longer has was kept")
	}
	w.Hub.ShareEmails(false)
}

// Only de and en are languages of the pages; the new rows' created_at is the app's clock, in the stored format.
func TestLanguageAndCreatedAtOfANewRow(t *testing.T) {
	w := apitest.New(t)
	w.Clock.Set(time.Date(2026, 10, 30, 12, 30, 45, 123456000, time.UTC))
	w.Hub.Add("Lena", "CHILD", fakehub.Language("fr"))
	w.Hub.Add("Mia", "CHILD", fakehub.Language("en"))
	w.Login(w.Admin)
	var lena *string
	var created string
	if err := w.DB.QueryRow("SELECT language, CAST(created_at AS TEXT) FROM users WHERE name = 'Lena'").Scan(&lena, &created); err != nil {
		t.Fatal(err)
	}
	if lena != nil || created != "2026-10-30 12:30:45.123456" {
		t.Fatalf("Lena: language %v, created_at %q", lena, created)
	}
	var mia string
	if err := w.DB.QueryRow("SELECT language FROM users WHERE name = 'Mia'").Scan(&mia); err != nil || mia != "en" {
		t.Fatalf("Mia: %q, %v", mia, err)
	}
	var theme string
	if err := w.DB.QueryRow("SELECT theme FROM users WHERE name = 'Mia'").Scan(&theme); err != nil || theme != "aurora" {
		t.Fatalf("Mia's theme: %q, %v", theme, err)
	}
}

// A hub that sends a role this code doesn't know changes nothing.
func TestAnUnknownRoleChangesNothing(t *testing.T) {
	w := apitest.New(t)
	w.Login(w.Admin)
	w.Hub.Add("Lena", "CHILD")
	w.Hub.Edit("Lena", func(p *hub.Person) { p.Role = "BOSS" })
	if _, err := w.People.Refresh(context.Background(), hub.Login{Token: fakehub.Token(apitest.Admin)}, true); err == nil ||
		!strings.Contains(err.Error(), "BOSS") {
		t.Fatalf("err = %v", err)
	}
	var n int
	if err := w.DB.QueryRow("SELECT count(*) FROM users").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
}

// At most once a minute, unless forced; the hub listing no one for the login changes nothing.
func TestRefreshOnceAMinuteUnlessForced(t *testing.T) {
	w := apitest.New(t)
	now := time.Unix(5000, 0)
	w.People.IntervalNow = func() time.Time { return now }
	asked := 0
	w.Client.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if strings.HasSuffix(path, "/people") {
			asked++
		}
		return w.Hub.Transport(path, headers)
	}
	login := hub.Login{Token: fakehub.Token(apitest.Admin)}
	ran := func(force bool) bool {
		t.Helper()
		ran, err := w.People.Refresh(context.Background(), login, force)
		if err != nil {
			t.Fatal(err)
		}
		return ran
	}
	if !ran(false) || ran(false) || !ran(true) || asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
	now = now.Add(59 * time.Second)
	if ran(false) {
		t.Fatal("refreshed after 59 seconds")
	}
	now = now.Add(time.Second)
	if !ran(false) {
		t.Fatal("not refreshed after a minute")
	}
	// No one listed for a person without access: nothing changes, and it is asked again next time
	w.Hub.DiscardAccess(apitest.Admin)
	w.People.Forget()
	if !ran(false) || !ran(false) {
		t.Fatal("a refresh that listed no one counted as done")
	}
	var active bool
	if err := w.DB.QueryRow("SELECT is_active FROM users WHERE name = 'Admin'").Scan(&active); err != nil || !active {
		t.Fatalf("Admin active: %v, %v", active, err)
	}
}
