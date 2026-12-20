package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

const admin = apitest.Admin

func me(w *apitest.World, as *apitest.Person) *http.Response { return w.Get("/api/me", as) }

// names are the people /api/users lists for as.
func names(w *apitest.World, path string, as *apitest.Person) []string {
	var found []string
	for _, u := range w.List(w.Get(path, as)) {
		found = append(found, u["name"].(string))
	}
	return found
}

func contains(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

// peopleDown is a transport whose people list fails (the session still answers); asked counts the people requests.
func peopleDown(w *apitest.World, asked *int) hub.Transport {
	return func(path string, headers map[string]string) (int, []byte, error) {
		if strings.HasSuffix(path, "/people") {
			if asked != nil {
				*asked++
			}
			return 0, nil, fmt.Errorf("%w: down", hub.ErrUnavailable)
		}
		return w.Hub.Transport(path, headers)
	}
}

// user is the users row of a person, by name.
func user(t *testing.T, w *apitest.World, name string) (row struct {
	ID       int64
	Name     string
	Key      string
	Role     string
	HubID    *int64
	Active   bool
	Email    *string
	Theme    *string
	Language *string
}) {
	t.Helper()
	err := w.DB.QueryRow(`SELECT id, name, name_key, role, hub_id, is_active, email, theme, language
		FROM users WHERE name = ?`, name).
		Scan(&row.ID, &row.Name, &row.Key, &row.Role, &row.HubID, &row.Active, &row.Email, &row.Theme, &row.Language)
	if err != nil {
		t.Fatalf("the row of %s: %v", name, err)
	}
	return row
}

func login(name string) hub.Login { return hub.Login{Token: fakehub.Token(name)} }

func refresh(w *apitest.World, name string, force bool) error {
	_, err := w.People.Refresh(context.Background(), login(name), force)
	return err
}

func setThemeHere(t *testing.T, w *apitest.World, name, theme string) {
	t.Helper()
	w.Exec("UPDATE users SET theme = ? WHERE name = ?", theme, name)
}

func theme(w *apitest.World, r *http.Response) any {
	w.WantStatus(r, 200)
	return w.JSON(r)["theme"]
}

// holdPeople makes the first request for the people wait until release is closed (entered is closed when it is
// waiting), as another request's slow refresh does.
func holdPeople(w *apitest.World) (entered chan struct{}, release func()) {
	entered, released := make(chan struct{}), make(chan struct{})
	first := make(chan struct{}, 1)
	first <- struct{}{}
	w.Client.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		status, body, err := w.Hub.Transport(path, headers)
		if strings.HasSuffix(path, "/people") {
			select {
			case <-first:
				close(entered)
				select {
				case <-released:
				case <-time.After(10 * time.Second):
				}
			default:
			}
		}
		return status, body, err
	}
	return entered, func() { close(released) }
}

func itoa(n int64) string { return fmt.Sprint(n) }
