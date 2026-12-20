package api_test

import (
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
)

// The login guards run before the body is validated, in Python's order: 401, csrf, 503, no_access, parents_only.
func TestGuardOrder(t *testing.T) {
	const unreadable = `{"week_start": `
	w := apitest.New(t)
	w.Login(w.Admin)
	lena := w.Child("Lena")

	// An unreadable body without a login: 401, not a 422
	w.WantError(w.SendRaw("PATCH", "/api/settings", unreadable), 401, "not_logged_in")
	w.WantError(w.Send("PATCH", "/api/settings", map[string]any{"week_start": 99}), 401, "not_logged_in")

	// A child on a parents' route with a bad body: 403 parents_only
	w.WantError(w.SendRaw("PATCH", "/api/settings", unreadable, lena.Headers()), 403, "parents_only")
	w.WantError(w.Do("PATCH", "/api/settings", map[string]any{"week_start": 99}, lena), 403, "parents_only")

	// A change with the cookie but no header: 403 csrf, also for an invalid body, and before the role is looked at
	cookie := apitest.Cookie("Lena", false)
	w.WantError(w.SendRaw("PATCH", "/api/settings", unreadable, cookie), 403, "csrf")
	w.WantError(w.Send("PATCH", "/api/settings", map[string]any{"week_start": 99}, cookie), 403, "csrf")
	w.WantError(w.Send("PATCH", "/api/settings", map[string]any{"week_start": 0}, cookie), 403, "csrf")
	// ... and with the header, the role is next
	w.WantError(w.Send("PATCH", "/api/settings", map[string]any{"week_start": 99}, cookie.With(apitest.CSRF)), 403, "parents_only")

	// Without access: no_access, before the role and the body
	w.Hub.RemoveAccess("Lena")
	w.WantError(w.Do("PATCH", "/api/settings", map[string]any{"week_start": 99}, lena), 403, "no_access")

	// The hub down: 503 before no_access
	w.Hub.Down(true)
	w.Client.Forget(nil)
	w.WantError(w.Do("PATCH", "/api/settings", map[string]any{"week_start": 99}, w.Admin), 503, "hub_unavailable")
	w.Hub.Down(false)

	// A parent with a bad body: now the body counts
	w.WantStatus(w.SendRaw("PATCH", "/api/settings", unreadable, w.Admin.Headers()), 422)
	w.WantStatus(w.Do("PATCH", "/api/settings", map[string]any{"week_start": 99}, w.Admin), 422)
}
