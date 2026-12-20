package apierr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &logged
}

// A client that went away mid-request is no error of the app
func TestAClientHangingUpIsNotLoggedAsAnError(t *testing.T) {
	logged := captureLog(t)
	newError(500, "unexpected error occurred", fmt.Errorf("things: user 25: %w", context.Canceled))
	if strings.Contains(logged.String(), "level=ERROR") {
		t.Fatalf("log = %q", logged.String())
	}
}

// A deadline is worth seeing: a slow database or hub
func TestADeadlineIsStillLogged(t *testing.T) {
	logged := captureLog(t)
	newError(500, "unexpected error occurred", fmt.Errorf("hub: %w", context.DeadlineExceeded))
	if !strings.Contains(logged.String(), "level=ERROR") || !strings.Contains(logged.String(), "deadline") {
		t.Fatalf("log = %q", logged.String())
	}
}

func TestNotFoundAndRefused(t *testing.T) {
	var e *Error
	if err := NotFound("recipe_not_found"); !errors.As(err, &e) || e.Status != 404 || e.Detail != "recipe_not_found" {
		t.Errorf("NotFound = %#v", err)
	}
	wrapped := fmt.Errorf("import: %w", Refuse("too_big", map[string]any{"max": 3}))
	if err := Answer(wrapped); !errors.As(err, &e) || e.Status != 400 ||
		!reflect.DeepEqual(e.Detail, map[string]any{"code": "too_big", "max": 3}) {
		t.Errorf("Answer(Refuse) = %#v", err)
	}
	if err := Answer(Missing("gone", nil)); !errors.As(err, &e) || e.Status != 404 || e.Detail != "gone" {
		t.Errorf("Answer(Missing) = %#v", err)
	}
	plain := errors.New("x")
	if Answer(plain) != plain {
		t.Error("another error changed")
	}
}
