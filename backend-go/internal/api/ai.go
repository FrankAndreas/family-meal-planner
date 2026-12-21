package api

// The AI's status and usage (ai_api.py); the calls themselves are in ai.TakeCall, and the routes that use the AI are
// in recipes.go (translate) and categorize.go.

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
)

// AiStatusOut is schemas.AiStatusOut.
type AiStatusOut struct {
	Enabled           bool  `json:"enabled"`
	CallsLeftThisHour int64 `json:"calls_left_this_hour"`
}

// AiUsageRow is schemas.AiUsageRow.
type AiUsageRow struct {
	UserName string `json:"user_name"`
	Calls    int64  `json:"calls"`
}

// AiUsageOut is schemas.AiUsageOut: AI calls this month per person, and all calls ever.
type AiUsageOut struct {
	Month []AiUsageRow `json:"month"`
	Total int64        `json:"total"`
}

// takeCall counts the call of the person asking (before, and apart from, the request to the service), or answers
// the refusal: 503 ai_off, 429 ai_limit.
func (s *server) takeCall(ctx context.Context, purpose string, itemID, recipeID *int64) (int64, error) {
	id, err := ai.TakeCall(ctx, s.DB, ai.FromConfig(s.Settings), s.Now(), auth.FromContext(ctx).ID, purpose, itemID, recipeID)
	return id, apierr.Answer(err)
}

func (s *server) registerAI() {
	tags := []string{"ai"}

	loggedIn(s, huma.Operation{
		OperationID: "ai_status", Method: http.MethodGet, Path: "/api/ai/status", Tags: tags, Summary: "Ai Status",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body AiStatusOut }, error) {
		settings := ai.FromConfig(s.Settings)
		out := AiStatusOut{Enabled: settings.Enabled()}
		if out.Enabled {
			calls, err := ai.CallsLastHour(ctx, q.New(s.DB), auth.FromContext(ctx).ID, s.Now())
			if err != nil {
				return nil, err
			}
			out.CallsLeftThisHour = max(0, int64(settings.CallsPerHour-len(calls)))
		}
		return &struct{ Body AiStatusOut }{out}, nil
	})

	parentOnly(s, huma.Operation{
		OperationID: "ai_usage", Method: http.MethodGet, Path: "/api/ai/usage", Tags: tags, Summary: "Ai Usage",
		Description: "AI calls this month per person, and all calls ever (the costs themselves are in Infomaniak's manager).",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body AiUsageOut }, error) {
		now := s.Now().UTC()
		monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		tx := q.New(s.DB)
		rows, err := tx.AiCallsPerUserSince(ctx, stored.Time{Time: monthStart})
		if err != nil {
			return nil, err
		}
		total, err := tx.CountAiCalls(ctx)
		if err != nil {
			return nil, err
		}
		out := AiUsageOut{Month: make([]AiUsageRow, 0, len(rows)), Total: total}
		for _, r := range rows {
			out.Month = append(out.Month, AiUsageRow{UserName: r.UserName, Calls: r.Calls})
		}
		return &struct{ Body AiUsageOut }{out}, nil
	})
}
