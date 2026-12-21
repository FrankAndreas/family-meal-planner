// Package weeks is the week's days (weeks.py) and "today at home" (timeutil.py). Days are time.Time at midnight UTC, as
// stored.Date holds them.
package weeks

import "time"

// Day is the date of t's year, month and day, at midnight UTC.
func Day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Today is today at home (the configured time zone; nil is UTC), which decides what counts as eaten.
func Today(now time.Time, zone *time.Location) time.Time {
	if zone == nil {
		zone = time.UTC
	}
	return Day(now.In(zone))
}

// weekday is Python's: 0 = Monday.
func weekday(day time.Time) int { return (int(day.Weekday()) + 6) % 7 }

// StartOf is week_start_of: the first day of the week `day` is in; weekStart is a Python weekday (0 = Monday).
func StartOf(day time.Time, weekStart int) time.Time {
	back := ((weekday(day)-weekStart)%7 + 7) % 7
	return Day(day).AddDate(0, 0, -back)
}

// Days is week_days: the seven days from start.
func Days(start time.Time) []time.Time {
	days := make([]time.Time, 7)
	for n := range days {
		days[n] = Day(start).AddDate(0, 0, n)
	}
	return days
}

// Of is the week `day` is in: its first and its last day.
func Of(day time.Time, weekStart int) (start, end time.Time) {
	start = StartOf(day, weekStart)
	return start, start.AddDate(0, 0, 6)
}
