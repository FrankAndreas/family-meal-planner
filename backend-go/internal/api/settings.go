package api

// The family's settings (settings_api.py).

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/settings"
)

// SettingsOut is schemas.SettingsOut.
type SettingsOut struct {
	FamilySize int64    `json:"family_size"`
	WeekStart  int64    `json:"week_start"`
	Staples    []string `json:"staples"`
}

// Staple is one word of what is always at home: at most 40 characters before it is trimmed.
type Staple string

// Schema is the word's: a string of at most 40 characters.
func (Staple) Schema(huma.Registry) *huma.Schema {
	max := 40
	return &huma.Schema{Type: huma.TypeString, MaxLength: &max}
}

// SettingsPatch is schemas.SettingsPatch: what is sent changes, null (or leaving a key out) leaves it.
type SettingsPatch struct {
	FamilySize *int64 `json:"family_size,omitempty" nullable:"true" minimum:"1" maximum:"20"`
	// Python weekday: 0 = Monday ... 6 = Sunday
	WeekStart *int64 `json:"week_start,omitempty" nullable:"true" minimum:"0" maximum:"6"`
	// What's always at home; blanks trimmed, the same word twice (any case) kept once
	Staples *[]Staple `json:"staples,omitempty" nullable:"true" maxItems:"50"`
}

func out(s settings.Settings) *struct{ Body SettingsOut } {
	return &struct{ Body SettingsOut }{SettingsOut{FamilySize: s.FamilySize, WeekStart: s.WeekStart, Staples: s.Staples}}
}

func (s *server) registerSettings() {
	loggedIn(s, huma.Operation{
		OperationID: "read_settings", Method: http.MethodGet, Path: "/api/settings", Tags: []string{"settings"},
		Summary: "Read Settings",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body SettingsOut }, error) {
		found, err := settings.Get(ctx, q.New(s.DB))
		if err != nil {
			return nil, err
		}
		return out(found), nil
	})

	parentOnly(s, huma.Operation{
		OperationID: "update_settings", Method: http.MethodPatch, Path: "/api/settings", Tags: []string{"settings"},
		Summary: "Update Settings",
	}, func(ctx context.Context, in *struct{ Body SettingsPatch }) (*struct{ Body SettingsOut }, error) {
		patch := settings.Patch{FamilySize: in.Body.FamilySize, WeekStart: in.Body.WeekStart}
		if in.Body.Staples != nil {
			words := make([]string, 0, len(*in.Body.Staples))
			for _, w := range *in.Body.Staples {
				words = append(words, string(w))
			}
			cleaned, err := settings.CleanStaples(words)
			if errors.Is(err, settings.ErrStapleEmpty) {
				return nil, &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{
					{Type: "value_error", Loc: []any{"body", "staples"}, Msg: "Value error, " + err.Error()},
				}}
			}
			patch.Staples, patch.SetStaples = cleaned, true
		}
		// A write finishes when the client hangs up
		changed, err := settings.Update(context.WithoutCancel(ctx), s.DB, patch)
		if err != nil {
			return nil, err
		}
		return out(changed), nil
	})
}
