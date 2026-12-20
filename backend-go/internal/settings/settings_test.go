package settings_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/settings"
)

// test_reading_the_settings_writes_nothing: a database that has the schema but no settings row (as the tests of the
// other parts build theirs) stays so when the settings are only read, and the read fails instead of inventing the row.
func TestReadingTheSettingsWritesNothing(t *testing.T) {
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "meals.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	create, err := os.ReadFile("../db/create_0013.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(string(create)); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Get(context.Background(), q.New(conn)); !errors.Is(err, settings.ErrMissing) {
		t.Fatalf("Get = %v, want ErrMissing", err)
	}
	var n int
	if err := conn.QueryRow("SELECT count(*) FROM settings").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d settings rows after reading, %v; want 0", n, err)
	}
	if _, err := settings.Update(context.Background(), conn, settings.Patch{}); !errors.Is(err, settings.ErrMissing) {
		t.Fatalf("Update = %v, want ErrMissing", err)
	}
	if err := conn.QueryRow("SELECT count(*) FROM settings").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d settings rows after a failed update, %v; want 0", n, err)
	}
}

func TestCleanStaples(t *testing.T) {
	got, err := settings.CleanStaples([]string{" Butter ", "salz", "Salz"})
	if err != nil || !slices.Equal(got, []string{"Butter", "salz"}) {
		t.Errorf("CleanStaples = %q, %v", got, err)
	}
	if _, err := settings.CleanStaples([]string{" Butter ", "salz", "Salz", ""}); !errors.Is(err, settings.ErrStapleEmpty) {
		t.Errorf("a blank word: %v", err)
	}
	if got, err := settings.CleanStaples([]string{}); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no words: %v, %v", got, err)
	}
}
