package db

import "github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"

// Time is a datetime column, and NullTime one that may be NULL: naive UTC text with microseconds, as Python's
// SQLAlchemy wrote it ("2026-12-20 07:05:03.000400").
type (
	Time     = stored.Time
	NullTime = stored.NullTime
)

// JSON is a JSON column of the type T, written as Python's json.dumps writes it.
type JSON[T any] = stored.JSON[T]
