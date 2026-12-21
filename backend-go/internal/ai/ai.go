// Package ai is the AI (Infomaniak's OpenAI-compatible service, as in family-budget-dashboard): reading recipes from
// mails and pages, translating them, sorting them into categories (ai.py). Only parents start it, each call counts
// against an hourly limit and stays in the usage log. The answer is untrusted: it becomes a draft a person checks.
//
// The token and product ID come from the environment and never appear in a response or a log line.
package ai

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
)

const (
	// Timeout is how long the service may take (TIMEOUT_SECONDS).
	Timeout = 90 * time.Second
	// Endpoint is the service's path (ENDPOINT), the only thing a log line says about it.
	Endpoint = "/chat/completions"
	// ImageSide is the longest side of a picture sent, and ImageQuality its JPEG quality.
	ImageSide    = 2000
	ImageQuality = 90
	// MaxIngredients and MaxSteps are what a draft takes of an answer, MaxText how much text goes out.
	MaxIngredients = 100
	MaxSteps       = 60
	MaxText        = 20_000
	// MaxImages is the pictures per call: a long Facebook recipe fits in a few screenshots; more only costs.
	MaxImages = 10
)

// Settings are the AI's (ai.Settings): the token and product ID come from the environment.
type Settings struct {
	Token        string
	ProductID    string
	Model        string
	CallsPerHour int
}

// FromConfig is Settings.from_env: the AI part of the app's settings.
func FromConfig(c config.Settings) Settings {
	return Settings{Token: c.AIToken, ProductID: c.AIProductID, Model: c.AIModel, CallsPerHour: c.AICallsPerHour}
}

// Enabled says whether the AI is switched on: a token, a product ID and a positive number of calls.
func (s Settings) Enabled() bool {
	return s.Token != "" && s.ProductID != "" && s.CallsPerHour > 0
}

// ErrFailed is AiFailed: no usable answer. The service was down, or answered something that isn't what was asked.
var ErrFailed = errors.New("ai: no usable answer")

// Off is AiOff: the AI isn't configured (503 ai_off).
func Off() *apierr.Refused {
	return &apierr.Refused{Code: "ai_off", Status: 503}
}

// Limit is AiLimit: the person's calls of the last hour are used up; `minutes` until the next one (429 ai_limit).
func Limit(minutes int) *apierr.Refused {
	return &apierr.Refused{Code: "ai_limit", Params: map[string]any{"minutes": minutes}, Status: 429}
}

// CallsLastHour is calls_last_hour: when the person made the calls of the last hour, oldest first.
func CallsLastHour(ctx context.Context, tx *q.Queries, user int64, now time.Time) ([]time.Time, error) {
	rows, err := tx.AiCallTimesSince(ctx, q.AiCallTimesSinceParams{
		UserID: sql.NullInt64{Int64: user, Valid: true}, At: stored.Time{Time: now.Add(-time.Hour)},
	})
	if err != nil {
		return nil, err
	}
	times := make([]time.Time, len(rows))
	for i, r := range rows {
		times[i] = r.Time
	}
	return times, nil
}

// TakeCall counts one AI call for the person, or refuses: Off, or Limit when the last hour's calls are used up. It
// returns the call's id (SetTokens). It runs in a short transaction of its own: call it before, and never inside,
// another one, and before the request to the service, which it must not wait for.
func TakeCall(ctx context.Context, conn *sql.DB, s Settings, now time.Time, user int64, purpose string, itemID, recipeID *int64) (int64, error) {
	if !s.Enabled() {
		return 0, Off()
	}
	var id int64
	err := db.InTx(ctx, conn, func(tx *q.Queries) error {
		calls, err := CallsLastHour(ctx, tx, user, now)
		if err != nil {
			return err
		}
		if len(calls) >= s.CallsPerHour {
			wait := calls[0].Add(time.Hour).Sub(now).Seconds()
			return Limit(max(1, int(math.Ceil(wait/60))))
		}
		id, err = tx.InsertAiCall(ctx, q.InsertAiCallParams{
			UserID: sql.NullInt64{Int64: user, Valid: true}, At: stored.Time{Time: now}, Purpose: purpose,
			ItemID: nullInt(itemID), RecipeID: nullInt(recipeID),
		})
		return err
	})
	return id, err
}

// SetTokens writes the tokens the service reported into the call (nil: none reported). Inside the caller's
// transaction, when it has one.
func SetTokens(ctx context.Context, tx *q.Queries, call int64, tokens *int64) error {
	return tx.SetAiCallTokens(ctx, q.SetAiCallTokensParams{Tokens: nullInt(tokens), ID: call})
}

func nullInt(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}
