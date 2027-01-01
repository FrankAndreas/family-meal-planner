package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend/internal/plan"
)

// WallMenu is the menu of today and tomorrow, for the family hub's screen on the wall.
type WallMenu struct {
	Days []WallDay `json:"days"`
}

// WallDay is a day's meals in their order.
type WallDay struct {
	Date  string     `json:"date" format:"date"`
	Meals []WallMeal `json:"meals"`
}

// WallMeal is a recipe's title or the note.
type WallMeal struct {
	Slot  string `json:"slot" enum:"breakfast,snack,lunch,dinner"`
	Title string `json:"title"`
}

// registerWall adds what the hub reads for its wall (family-hub's spec 2027-01-01 wall today). Nobody is logged in
// there: the hub shows it is the hub by WALL_KEY, at home only.
func (s *server) registerWall() {
	huma.Register(s.api, huma.Operation{
		OperationID: "read_wall", Method: http.MethodGet, Path: "/api/wall", Tags: []string{"wall"}, Summary: "Read Wall",
		Description: "The menu of today and tomorrow for the family hub's screen on the wall; protected by a shared key, not a login.",
	}, func(ctx context.Context, in *struct {
		Key string `header:"X-Wall-Key"`
	}) (*struct{ Body WallMenu }, error) {
		if s.Settings.WallKey == "" {
			return nil, apierr.NotFound("wall_off")
		}
		if auth.IsOutside(request(ctx)) || !sameSecret(in.Key, s.Settings.WallKey) {
			slog.Warn("/wall: a wrong or missing key, or a request from outside")
			return nil, apierr.New(http.StatusForbidden, "wall_key", nil)
		}
		tx := q.New(s.DB)
		today := s.day()
		tomorrow := today.AddDate(0, 0, 1)
		entries, err := plan.Between(ctx, tx, today, tomorrow)
		if err != nil {
			return nil, err
		}
		recipes, err := plan.Recipes(ctx, tx, entries)
		if err != nil {
			return nil, err
		}
		out := WallMenu{Days: []WallDay{{Date: dayText(today)}, {Date: dayText(tomorrow)}}}
		for _, e := range entries {
			meal := WallMeal{Slot: e.Slot, Title: e.Note.String}
			if e.RecipeID.Valid {
				meal.Title = recipes[e.RecipeID.Int64].Title
			}
			day := &out.Days[0]
			if dayText(e.Date.Time) == out.Days[1].Date {
				day = &out.Days[1]
			}
			day.Meals = append(day.Meals, meal)
		}
		return &struct{ Body WallMenu }{out}, nil
	})
}
