package weeks_test

// tests/test_weeks.py

import (
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/weeks"
)

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestWeekStartOf(t *testing.T) {
	for _, c := range []struct {
		day       time.Time
		weekStart int
		want      time.Time
	}{
		{date(2026, 10, 30), 5, date(2026, 10, 24)}, // Friday, Saturday start: the Saturday before
		{date(2026, 10, 31), 5, date(2026, 10, 31)}, // the Saturday itself
		{date(2026, 10, 29), 0, date(2026, 10, 26)}, // Thursday, Monday start
		{date(2026, 11, 1), 6, date(2026, 11, 1)},   // Sunday start on a Sunday
	} {
		if got := weeks.StartOf(c.day, c.weekStart); !got.Equal(c.want) {
			t.Errorf("StartOf(%v, %d) = %v, want %v", c.day, c.weekStart, got, c.want)
		}
	}
}

func TestWeekDays(t *testing.T) {
	days := weeks.Days(date(2026, 10, 31))
	if len(days) != 7 || !days[0].Equal(date(2026, 10, 31)) || !days[6].Equal(date(2026, 11, 6)) {
		t.Fatalf("days = %v", days)
	}
}

func TestOf(t *testing.T) {
	start, end := weeks.Of(date(2026, 12, 23), 0)
	if !start.Equal(date(2026, 12, 21)) || !end.Equal(date(2026, 12, 27)) {
		t.Fatalf("%v %v", start, end)
	}
}

func TestTodayInZurich(t *testing.T) {
	zurich, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	// 23:30 UTC on Sunday the 20th is half past midnight on Monday the 21st at home
	got := weeks.Today(time.Date(2026, 12, 20, 23, 30, 0, 0, time.UTC), zurich)
	if !got.Equal(date(2026, 12, 21)) {
		t.Fatalf("today = %v", got)
	}
}
