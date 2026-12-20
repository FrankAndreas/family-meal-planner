package api

// Who is logged in, and the planner's people (users_api.py). They come from the family hub: login, name, role and
// language are managed there; the planner keeps its own data per person and deletes it for people the hub removed.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
)

// UserRole is a person's role, as the database and the API name it.
type UserRole string

// Schema is the role's component in the API document.
func (UserRole) Schema(r huma.Registry) *huma.Schema {
	if _, ok := r.Map()["UserRole"]; !ok {
		role := &huma.Schema{Type: huma.TypeString, Enum: []any{"PARENT", "CHILD"}, Title: "UserRole"}
		// Huma does this for the schemas it makes, not for one put into the registry: a refusal would have no text
		role.PrecomputeMessages()
		r.Map()["UserRole"] = role
	}
	return &huma.Schema{Ref: "#/components/schemas/UserRole"}
}

// UserOut is a person of the planner (schemas.UserOut).
type UserOut struct {
	ID   int64    `json:"id"`
	Name string   `json:"name"`
	Role UserRole `json:"role"`
	// The language the person sees: their own choice, or the default language
	Language       string `json:"language" enum:"de,en"`
	LanguageChosen bool   `json:"language_chosen"`
	// The person's look from the family hub (family-hub-theme); the page shows the default for one it doesn't know
	Theme string `json:"theme"`
	// Confirmed in the family hub and shared with the planner: recipe mails come from it
	Email *string `json:"email" nullable:"true"`
}

func (s *server) userOut(u q.User) UserOut {
	out := UserOut{
		ID: u.ID, Name: u.Name, Role: UserRole(u.Role), Language: u.Language.String,
		LanguageChosen: u.Language.Valid, Theme: u.Theme.String,
	}
	if !u.Language.Valid {
		out.Language = s.Settings.DefaultLanguage
	}
	if out.Theme == "" {
		out.Theme = "aurora"
	}
	if u.Email.Valid {
		out.Email = &u.Email.String
	}
	return out
}

type configOut struct {
	DefaultLanguage string `json:"default_language" enum:"de,en"`
}

type hubLinkOut struct {
	LoginURL  string `json:"login_url"`
	LogoutURL string `json:"logout_url"`
}

type userPath struct {
	UserID int64 `path:"user_id"`
}

// askTheHub: the family list shows the hub's current state, not the one of up to a minute ago.
func (s *server) askTheHub(ctx context.Context) error {
	login, _ := auth.RequestLogin(request(ctx))
	if login == nil {
		return nil
	}
	if _, err := s.Auth.People.Refresh(ctx, *login, true); errors.Is(err, hub.ErrUnavailable) {
		return apierr.New(http.StatusServiceUnavailable, "hub_unavailable", nil)
	} else if err != nil {
		return err
	}
	return nil
}

func (s *server) registerUsers() {
	huma.Register(s.api, huma.Operation{
		OperationID: "public_config", Method: http.MethodGet, Path: "/api/config", Tags: []string{"users"},
		Summary: "Public Config",
		Description: `What the pages need before anyone is logged in (e.g. "no access"): the language for browsers that ` +
			`speak neither German nor English.`,
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body configOut }, error) {
		return &struct{ Body configOut }{configOut{DefaultLanguage: s.Settings.DefaultLanguage}}, nil
	})

	huma.Register(s.api, huma.Operation{
		OperationID: "hub_link", Method: http.MethodGet, Path: "/api/hub", Tags: []string{"users"}, Summary: "Hub Link",
		Description: `Where browsers log in (the family hub's address at home) and out: at home the hub's logout page, ` +
			`which ends the login for every app; from outside Cloudflare Access's logout.`,
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body hubLinkOut }, error) {
		logout := s.Hub.PublicURL() + "/logout"
		if auth.IsOutside(request(ctx)) {
			logout = "/cdn-cgi/access/logout"
		}
		return &struct{ Body hubLinkOut }{hubLinkOut{LoginURL: s.Hub.PublicURL(), LogoutURL: logout}}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "me", Method: http.MethodGet, Path: "/api/me", Tags: []string{"users"}, Summary: "Me",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body UserOut }, error) {
		return &struct{ Body UserOut }{s.userOut(auth.FromContext(ctx).User)}, nil
	})

	parentOnly(s, huma.Operation{
		OperationID: "list_users", Method: http.MethodGet, Path: "/api/users", Tags: []string{"users"},
		Summary: "List Users", Description: "The people the hub lists for the planner.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []UserOut }, error) {
		if err := s.askTheHub(ctx); err != nil {
			return nil, err
		}
		rows, err := q.New(s.DB).ActiveUsers(ctx)
		return &struct{ Body []UserOut }{s.userOuts(rows)}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "removed_users", Method: http.MethodGet, Path: "/api/users/removed", Tags: []string{"users"},
		Summary:     "Removed Users",
		Description: "People the hub no longer lists: hidden with their data until a parent deletes it.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []UserOut }, error) {
		if err := s.askTheHub(ctx); err != nil {
			return nil, err
		}
		rows, err := q.New(s.DB).HiddenUsers(ctx)
		return &struct{ Body []UserOut }{s.userOuts(rows)}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "delete_user", Method: http.MethodDelete, Path: "/api/users/{user_id}", Tags: []string{"users"},
		Summary: "Delete User", DefaultStatus: http.StatusNoContent,
		Description: "Deletes a removed person's stars and favourites; their recipes and inbox items stay.",
	}, func(ctx context.Context, in *userPath) (*struct{}, error) {
		// A write finishes when the client hangs up
		ctx = context.WithoutCancel(ctx)
		return &struct{}{}, db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			user, err := tx.UserByID(ctx, in.UserID)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.NotFound("user_not_found")
			}
			if err != nil {
				return err
			}
			// Only people the hub no longer lists: an active family member's data is never deleted by mistake
			if user.IsActive {
				return apierr.New(http.StatusConflict, "still_in_hub", nil)
			}
			return tx.DeleteUser(ctx, in.UserID)
		})
	})
}

func (s *server) userOuts(rows []q.User) []UserOut {
	out := make([]UserOut, 0, len(rows))
	for _, u := range rows {
		out = append(out, s.userOut(u))
	}
	return out
}
