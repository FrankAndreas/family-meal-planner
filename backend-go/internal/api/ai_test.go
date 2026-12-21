package api_test

// tests/test_ai.py: the status and the usage. Invented data; the AI is a fake of the test's own.

import (
	"net/http"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
)

func TestStatusAndUsage(t *testing.T) {
	w := apitest.New(t, apitest.WithAIOn(2))
	lena := w.Child("Lena")
	w.Login(lena)
	now := time.Now().UTC()
	add := func(user int64, at time.Time) {
		w.Exec(`INSERT INTO ai_calls (user_id, at, purpose) VALUES (?, ?, 'import')`, user, stored.Time{Time: at})
	}
	add(w.Admin.ID, now)
	add(lena.ID, now)
	add(lena.ID, now.Add(-40*24*time.Hour))
	status := w.JSON(w.Get("/api/ai/status", w.Admin))
	if status["enabled"] != true || status["calls_left_this_hour"] != 1.0 || len(status) != 2 {
		t.Fatalf("status = %v", status)
	}
	usage := w.JSON(w.Get("/api/ai/usage", w.Admin))
	month := usage["month"].([]any)
	if usage["total"] != 3.0 || len(month) != 2 ||
		month[0].(map[string]any)["user_name"] != "Admin" || month[0].(map[string]any)["calls"] != 1.0 ||
		month[1].(map[string]any)["user_name"] != "Lena" || month[1].(map[string]any)["calls"] != 1.0 {
		t.Fatalf("usage = %v", usage)
	}
	if r := w.Get("/api/ai/usage", lena); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a child's usage: %d, want 403", r.StatusCode)
	}
}

func TestStatusWhenOff(t *testing.T) {
	w := apitest.New(t)
	status := w.JSON(w.Get("/api/ai/status", w.Admin))
	if status["enabled"] != false || status["calls_left_this_hour"] != 0.0 {
		t.Fatalf("status = %v", status)
	}
}
