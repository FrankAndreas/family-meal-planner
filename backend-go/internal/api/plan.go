package api

// The week plan (plan_api.py): the week, its entries, closing a week, the history, and where a recipe is planned.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/plan"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/settings"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/weeks"
)

const dateLayout = "2006-01-02"

// A date input is checked by format:"date" (a real day) and by the `pattern` of these tags: Python's date.fromisoformat takes
// the years 1 to 9999 only, Go's parser year 0 too. Every date input carries both (TestEveryDateInputHasTheYearCheck).

// EntryIn is schemas.EntryIn: a recipe or a note in a slot of a day. Its note is checked by validate (stripped first).
type EntryIn struct {
	Date     string   `json:"date" format:"date" pattern:"^(000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-[0-9]{2}-[0-9]{2}$"`
	Slot     string   `json:"slot" enum:"breakfast,snack,lunch,dinner"`
	RecipeID *int64   `json:"recipe_id,omitempty" nullable:"true"`
	Note     *string  `json:"note,omitempty" nullable:"true"`
	People   *float64 `json:"people,omitempty" nullable:"true" minimum:"0.5" maximum:"100"`
}

// EntryPatch is schemas.EntryPatch: what is sent changes, null (or leaving a key out) leaves it.
type EntryPatch struct {
	Date     *string  `json:"date,omitempty" nullable:"true" format:"date" pattern:"^(000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-[0-9]{2}-[0-9]{2}$"`
	Slot     *string  `json:"slot,omitempty" nullable:"true" enum:"breakfast,snack,lunch,dinner"`
	Position *int64   `json:"position,omitempty" nullable:"true" minimum:"0"`
	People   *float64 `json:"people,omitempty" nullable:"true" minimum:"0.5" maximum:"100"`
	Note     *string  `json:"note,omitempty" nullable:"true"`
	Eaten    *bool    `json:"eaten,omitempty" nullable:"true"`
}

// EntryOut is schemas.EntryOut.
type EntryOut struct {
	ID            int64            `json:"id"`
	Date          string           `json:"date" format:"date"`
	Slot          string           `json:"slot" enum:"breakfast,snack,lunch,dinner"`
	Position      int64            `json:"position"`
	Recipe        *recipes.Summary `json:"recipe"`
	RecipeDeleted bool             `json:"recipe_deleted"`
	Note          *string          `json:"note" nullable:"true"`
	People        *float64         `json:"people" nullable:"true"`
	Eaten         bool             `json:"eaten"`
}

// WeekOut is schemas.WeekOut.
type WeekOut struct {
	Start   string     `json:"start" format:"date"`
	End     string     `json:"end" format:"date"`
	Days    []string   `json:"days"`
	Today   string     `json:"today" format:"date"`
	Entries []EntryOut `json:"entries"`
	Closed  bool       `json:"closed"`
	// The week before is over, not closed, and had recipes planned: the planner offers to close it first
	PreviousNeedsClosing bool  `json:"previous_needs_closing"`
	PlannedSlots         int64 `json:"planned_slots"`
	TotalSlots           int64 `json:"total_slots"`
}

// CloseIn is schemas.CloseIn.
type CloseIn struct {
	Start string `json:"start" format:"date" pattern:"^(000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-[0-9]{2}-[0-9]{2}$"`
}

// PlannedOut is schemas.PlannedOut.
type PlannedOut struct {
	Date string `json:"date" format:"date"`
	Slot string `json:"slot" enum:"breakfast,snack,lunch,dinner"`
}

// parseDay reads a date Huma has checked.
func parseDay(text string) time.Time {
	day, _ := time.ParseInLocation(dateLayout, text, time.UTC)
	return day
}

func dayText(day time.Time) string { return day.Format(dateLayout) }

func storedDay(day time.Time) stored.Date { return stored.Date{Time: day} }

// today is today at home (timeutil.today), as a day.
func (s *server) day() time.Time { return weeks.Today(s.Now(), s.Settings.Location) }

// validate is what pydantic's EntryIn does beyond the schema: the note is stripped and counted, a blank one is none,
// and it is a recipe or a note.
func (in EntryIn) validate() (note *string, err error) {
	var bad invalid
	if in.Note != nil {
		stripped := pytext.Strip(*in.Note)
		bad.length(stripped, 0, 200, "note")
		if stripped != "" {
			note = &stripped
		}
	}
	if len(bad) > 0 {
		return nil, bad.err()
	}
	if (in.RecipeID == nil) == (note == nil) {
		bad.valueError("recipe_or_note")
	}
	return note, bad.err()
}

// validate is EntryPatch's note: stripped, 1 to 200 characters.
func (in EntryPatch) validate() (note *string, err error) {
	if in.Note == nil {
		return nil, nil
	}
	var bad invalid
	stripped := pytext.Strip(*in.Note)
	bad.length(stripped, 1, 200, "note")
	return &stripped, bad.err()
}

// entriesOut is entries_out: the entries as person `me` sees their recipes.
func (s *server) entriesOut(ctx context.Context, tx *q.Queries, entries []q.PlanEntry, me int64) ([]EntryOut, error) {
	found, err := plan.Recipes(ctx, tx, entries)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	votes, err := recipes.LoadVotes(ctx, tx, ids, dayText(s.day()))
	if err != nil {
		return nil, err
	}
	out := make([]EntryOut, 0, len(entries))
	for _, e := range entries {
		item := EntryOut{
			ID: e.ID, Date: dayText(e.Date.Time), Slot: e.Slot, Position: e.Position, Eaten: e.Eaten,
		}
		if e.RecipeID.Valid {
			r := found[e.RecipeID.Int64]
			summary := votes.Summary(r, me)
			item.Recipe = &summary
			item.RecipeDeleted = r.DeletedAt.Valid
		}
		if e.Note.Valid {
			item.Note = &e.Note.String
		}
		if e.People.Valid {
			item.People = &e.People.Float64
		}
		out = append(out, item)
	}
	return out, nil
}

// weekOut is week_out: the week starting on `start`.
func (s *server) weekOut(ctx context.Context, tx *q.Queries, start time.Time, me int64) (WeekOut, error) {
	days := weeks.Days(start)
	entries, err := plan.Between(ctx, tx, days[0], days[6])
	if err != nil {
		return WeekOut{}, err
	}
	today := s.day()
	counted, err := plan.CountedSlots(ctx, tx, days[0], today)
	if err != nil {
		return WeekOut{}, err
	}
	out := WeekOut{Start: dayText(days[0]), End: dayText(days[6]), Today: dayText(today), TotalSlots: int64(len(days) * len(counted))}
	for _, d := range days {
		out.Days = append(out.Days, dayText(d))
	}
	if out.Entries, err = s.entriesOut(ctx, tx, entries, me); err != nil {
		return WeekOut{}, err
	}
	if out.Closed, err = plan.Closed(ctx, tx, days[0], days[6]); err != nil {
		return WeekOut{}, err
	}
	if out.PreviousNeedsClosing, err = plan.NeedsClosing(ctx, tx, days[0], today); err != nil {
		return WeekOut{}, err
	}
	planned := map[[2]string]bool{}
	for _, e := range entries {
		for _, slot := range counted {
			if e.Slot == slot {
				planned[[2]string{dayText(e.Date.Time), e.Slot}] = true
			}
		}
	}
	out.PlannedSlots = int64(len(planned))
	return out, nil
}

func entryNotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("entry_not_found")
	}
	return err
}

// answerEntry is the entry as person `me` sees it, read when it is committed.
func (s *server) answerEntry(ctx context.Context, id, me int64) (*struct{ Body EntryOut }, error) {
	tx := q.New(s.DB)
	entry, err := tx.PlanEntryByID(ctx, id)
	if err != nil {
		return nil, entryNotFound(err)
	}
	out, err := s.entriesOut(ctx, tx, []q.PlanEntry{entry}, me)
	if err != nil {
		return nil, err
	}
	return &struct{ Body EntryOut }{out[0]}, nil
}

// leaveShoppingList: an entry moved out of the open shopping list's week loses its tick, so it comes back unticked (spec
// 2026-11-06).
func leaveShoppingList(ctx context.Context, tx *q.Queries, entry q.PlanEntry, day time.Time) error {
	lists, err := tx.ShoppingLists(ctx)
	if err != nil {
		return err
	}
	for _, list := range lists {
		if day.Before(list.WeekStart.Time) || day.After(list.WeekStart.AddDate(0, 0, 6)) {
			if err := tx.DeleteShoppingMeal(ctx, q.DeleteShoppingMealParams{ListID: list.ID, EntryID: entry.ID}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *server) registerPlan() {
	tags := []string{"plan"}

	loggedIn(s, huma.Operation{
		OperationID: "read_week", Method: http.MethodGet, Path: "/api/plan", Tags: tags, Summary: "Read Week",
	}, func(ctx context.Context, in *struct {
		Start string `query:"start" format:"date" pattern:"^(000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-[0-9]{2}-[0-9]{2}$"`
	}) (*struct{ Body WeekOut }, error) {
		tx := q.New(s.DB)
		set, err := settings.Get(ctx, tx)
		if err != nil {
			return nil, err
		}
		// Without a date: the week of tomorrow, so on the last day of a week the planner opens on the coming one
		day := s.day().AddDate(0, 0, 1)
		if in.Start != "" {
			day = parseDay(in.Start)
		}
		out, err := s.weekOut(ctx, tx, weeks.StartOf(day, int(set.WeekStart)), auth.FromContext(ctx).ID)
		return &struct{ Body WeekOut }{out}, err
	})

	loggedIn(s, huma.Operation{
		OperationID: "add_entry", Method: http.MethodPost, Path: "/api/plan/entries", Tags: tags, Summary: "Add Entry",
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct{ Body EntryIn }) (*struct{ Body EntryOut }, error) {
		note, err := in.Body.validate()
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		day := parseDay(in.Body.Date)
		// A write finishes when the client hangs up
		ctx = context.WithoutCancel(ctx)
		var id int64
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			var people sql.NullFloat64
			if in.Body.RecipeID != nil {
				recipe, err := recipes.Get(ctx, tx, *in.Body.RecipeID, true)
				if err != nil {
					return apierr.Answer(err)
				}
				if recipe.DeletedAt.Valid {
					return apierr.New(http.StatusBadRequest, "recipe_deleted", nil)
				}
				set, err := settings.Get(ctx, tx)
				if err != nil {
					return err
				}
				people = sql.NullFloat64{Float64: float64(set.FamilySize), Valid: true}
				if in.Body.People != nil {
					people.Float64 = *in.Body.People
				}
			}
			position, err := plan.NextPosition(ctx, tx, day, in.Body.Slot, 0)
			if err != nil {
				return err
			}
			params := q.InsertPlanEntryParams{
				Date: storedDay(day), Slot: in.Body.Slot, Position: position, People: people,
				CreatedBy: sql.NullInt64{Int64: me, Valid: true}, CreatedAt: stored.Time{Time: s.Now()},
			}
			if in.Body.RecipeID != nil {
				params.RecipeID = sql.NullInt64{Int64: *in.Body.RecipeID, Valid: true}
			}
			if note != nil {
				params.Note = sql.NullString{String: *note, Valid: true}
			}
			id, err = tx.InsertPlanEntry(ctx, params)
			return err
		})
		if err != nil {
			return nil, err
		}
		return s.answerEntry(ctx, id, me)
	})

	loggedIn(s, huma.Operation{
		OperationID: "update_entry", Method: http.MethodPatch, Path: "/api/plan/entries/{entry_id}", Tags: tags,
		Summary: "Update Entry",
	}, func(ctx context.Context, in *struct {
		EntryID int64 `path:"entry_id"`
		Body    EntryPatch
	}) (*struct{ Body EntryOut }, error) {
		note, err := in.Body.validate()
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		ctx = context.WithoutCancel(ctx)
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			entry, err := tx.PlanEntryByID(ctx, in.EntryID)
			if err != nil {
				return entryNotFound(err)
			}
			day, slot := entry.Date.Time, entry.Slot
			moved := false
			if in.Body.Date != nil {
				moved = moved || !parseDay(*in.Body.Date).Equal(day)
				day = parseDay(*in.Body.Date)
			}
			if in.Body.Slot != nil {
				moved = moved || *in.Body.Slot != slot
				slot = *in.Body.Slot
			}
			position := entry.Position
			switch {
			case in.Body.Position != nil:
				position = *in.Body.Position
			case moved:
				if position, err = plan.NextPosition(ctx, tx, day, slot, entry.ID); err != nil {
					return err
				}
			}
			people, noteNow, eaten := entry.People, entry.Note, entry.Eaten
			if in.Body.People != nil && entry.RecipeID.Valid {
				people = sql.NullFloat64{Float64: *in.Body.People, Valid: true}
			}
			if note != nil && !entry.RecipeID.Valid {
				noteNow = sql.NullString{String: *note, Valid: true}
			}
			if in.Body.Eaten != nil {
				eaten = *in.Body.Eaten
			}
			err = tx.UpdatePlanEntry(ctx, q.UpdatePlanEntryParams{
				Date: storedDay(day), Slot: slot, Position: position, Note: noteNow, People: people, Eaten: eaten, ID: entry.ID,
			})
			if err != nil || !moved {
				return err
			}
			return leaveShoppingList(ctx, tx, entry, day)
		})
		if err != nil {
			return nil, err
		}
		return s.answerEntry(ctx, in.EntryID, me)
	})

	loggedIn(s, huma.Operation{
		OperationID: "delete_entry", Method: http.MethodDelete, Path: "/api/plan/entries/{entry_id}", Tags: tags,
		Summary: "Delete Entry", DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		EntryID int64 `path:"entry_id"`
	}) (*struct{}, error) {
		ctx = context.WithoutCancel(ctx)
		return &struct{}{}, db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			if _, err := tx.PlanEntryByID(ctx, in.EntryID); err != nil {
				return entryNotFound(err)
			}
			return tx.DeletePlanEntry(ctx, in.EntryID)
		})
	})

	loggedIn(s, huma.Operation{
		OperationID: "close_week", Method: http.MethodPost, Path: "/api/plan/close", Tags: tags, Summary: "Close Week",
	}, func(ctx context.Context, in *struct{ Body CloseIn }) (*struct{ Body WeekOut }, error) {
		me := auth.FromContext(ctx).ID
		ctx = context.WithoutCancel(ctx)
		var start time.Time
		err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			set, err := settings.Get(ctx, tx)
			if err != nil {
				return err
			}
			start = weeks.StartOf(parseDay(in.Body.Start), int(set.WeekStart))
			end := start.AddDate(0, 0, 6)
			if end.After(s.day()) {
				return apierr.New(http.StatusBadRequest, "week_not_over", nil)
			}
			if _, err := tx.ClosureByStart(ctx, storedDay(start)); err == nil {
				return nil
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			return tx.InsertClosure(ctx, q.InsertClosureParams{
				Start: storedDay(start), End: storedDay(end), ClosedBy: sql.NullInt64{Int64: me, Valid: true},
				ClosedAt: stored.Time{Time: s.Now()},
			})
		})
		if err != nil {
			return nil, err
		}
		out, err := s.weekOut(ctx, q.New(s.DB), start, me)
		return &struct{ Body WeekOut }{out}, err
	})

	loggedIn(s, huma.Operation{
		OperationID: "history", Method: http.MethodGet, Path: "/api/plan/history", Tags: tags, Summary: "History",
		Description: "Past weeks with entries, newest first, all before the week of `before` (default: this week).",
	}, func(ctx context.Context, in *struct {
		Before string `query:"before" format:"date" pattern:"^(000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-[0-9]{2}-[0-9]{2}$"`
		Weeks  int    `query:"weeks" default:"8" minimum:"1" maximum:"52"`
	}) (*struct{ Body []WeekOut }, error) {
		tx := q.New(s.DB)
		set, err := settings.Get(ctx, tx)
		if err != nil {
			return nil, err
		}
		before := s.day()
		if in.Before != "" {
			before = parseDay(in.Before)
		}
		limit := weeks.StartOf(before, int(set.WeekStart))
		dates, err := tx.PlannedDatesBefore(ctx, storedDay(limit))
		if err != nil {
			return nil, err
		}
		var starts []time.Time
		seen := map[time.Time]bool{}
		for _, d := range dates {
			start := weeks.StartOf(d.Time, int(set.WeekStart))
			if !seen[start] {
				seen[start] = true
				starts = append(starts, start)
				if len(starts) == in.Weeks {
					break
				}
			}
		}
		out := make([]WeekOut, 0, len(starts))
		for _, start := range starts {
			week, err := s.weekOut(ctx, tx, start, auth.FromContext(ctx).ID)
			if err != nil {
				return nil, err
			}
			out = append(out, week)
		}
		return &struct{ Body []WeekOut }{out}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "recipe_history", Method: http.MethodGet, Path: "/api/recipes/{recipe_id}/history", Tags: tags,
		Summary: "Recipe History",
	}, func(ctx context.Context, in *recipePath) (*struct{ Body []string }, error) {
		tx := q.New(s.DB)
		if _, err := recipes.Get(ctx, tx, in.RecipeID, true); err != nil {
			return nil, apierr.Answer(err)
		}
		days, err := tx.EatenDatesOfRecipe(ctx, q.EatenDatesOfRecipeParams{
			RecipeID: sql.NullInt64{Int64: in.RecipeID, Valid: true}, Date: storedDay(s.day()),
		})
		out := make([]string, 0, len(days))
		for _, d := range days {
			out = append(out, dayText(d.Time))
		}
		return &struct{ Body []string }{out}, err
	})

	loggedIn(s, huma.Operation{
		OperationID: "recipe_planned", Method: http.MethodGet, Path: "/api/recipes/{recipe_id}/planned", Tags: tags,
		Summary:     "Recipe Planned",
		Description: "Where the recipe is planned from today on, shown on the recipe view so it isn't planned twice by accident.",
	}, func(ctx context.Context, in *recipePath) (*struct{ Body []PlannedOut }, error) {
		tx := q.New(s.DB)
		if _, err := recipes.Get(ctx, tx, in.RecipeID, true); err != nil {
			return nil, apierr.Answer(err)
		}
		rows, err := tx.PlannedPlacesOfRecipe(ctx, q.PlannedPlacesOfRecipeParams{
			RecipeID: sql.NullInt64{Int64: in.RecipeID, Valid: true}, Date: storedDay(s.day()),
		})
		if err != nil {
			return nil, err
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if !rows[i].Date.Equal(rows[j].Date.Time) {
				return rows[i].Date.Before(rows[j].Date.Time)
			}
			return plan.SlotIndex(rows[i].Slot) < plan.SlotIndex(rows[j].Slot)
		})
		out := make([]PlannedOut, 0, len(rows))
		for _, r := range rows {
			out = append(out, PlannedOut{Date: dayText(r.Date.Time), Slot: r.Slot})
		}
		return &struct{ Body []PlannedOut }{out}, nil
	})
}
