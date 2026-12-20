// Package settings is the family's settings, a single row (settings_store.py, settings_api.py).
package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// Settings are the family's settings.
type Settings struct {
	FamilySize int64
	// WeekStart is a Python weekday: 0 = Monday ... 6 = Sunday
	WeekStart int64
	// Staples are what is always at home: never shown as missing ("Was habe ich?")
	Staples []string
}

// Patch is the change PATCH /api/settings asks for: nil leaves the setting as it is.
type Patch struct {
	FamilySize *int64
	WeekStart  *int64
	Staples    []string
	// SetStaples says whether Staples was sent (an empty list is a list)
	SetStaples bool
}

// ErrMissing is get_settings' LookupError: the app creates the row on start (db.Setup), and reading never does.
var ErrMissing = errors.New("settings: no settings row; the app creates it on start (db.Setup)")

// ErrStapleEmpty is the SettingsPatch validator's ValueError("staple_empty").
var ErrStapleEmpty = errors.New("staple_empty")

// Get is the settings row. Only a read: it never writes.
func Get(ctx context.Context, tx *q.Queries) (Settings, error) {
	row, err := tx.GetSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{}, ErrMissing
	}
	if err != nil {
		return Settings{}, err
	}
	return Settings{FamilySize: row.FamilySize, WeekStart: row.WeekStart, Staples: row.Staples.V}, nil
}

// CleanStaples is SettingsPatch.clean_staples: blanks trimmed, the same word twice (any case) kept once, the first
// spelling. A word that is blank is refused with ErrStapleEmpty.
func CleanStaples(staples []string) ([]string, error) {
	result := []string{}
	seen := map[string]bool{}
	for _, raw := range staples {
		word := pytext.Strip(raw)
		if word == "" {
			return nil, ErrStapleEmpty
		}
		if key := pytext.Casefold(word); !seen[key] {
			seen[key] = true
			result = append(result, word)
		}
	}
	return result, nil
}

// Update applies the patch and returns the settings as they are now. The staples are cleaned already (CleanStaples).
// ctx should be detached from the request: a change finishes when the client hangs up.
func Update(ctx context.Context, conn *sql.DB, patch Patch) (Settings, error) {
	var out Settings
	err := db.InTx(ctx, conn, func(tx *q.Queries) error {
		current, err := Get(ctx, tx)
		if err != nil {
			return err
		}
		if patch.FamilySize != nil {
			current.FamilySize = *patch.FamilySize
		}
		if patch.WeekStart != nil {
			current.WeekStart = *patch.WeekStart
		}
		if patch.SetStaples {
			current.Staples = patch.Staples
		}
		err = tx.UpdateSettings(ctx, q.UpdateSettingsParams{
			FamilySize: current.FamilySize, WeekStart: current.WeekStart, Staples: stored.StringList{V: current.Staples},
		})
		if err != nil {
			return fmt.Errorf("settings: %w", err)
		}
		out = current
		return nil
	})
	return out, err
}
