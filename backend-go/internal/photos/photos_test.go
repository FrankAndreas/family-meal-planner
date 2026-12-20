package photos_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apitest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
)

// A photo removed while its card is made is not found (test_a_photo_removed_while_its_card_is_made_is_not_found).
func TestAPhotoRemovedWhileItsCardIsMadeIsNotFound(t *testing.T) {
	w := apitest.New(t) // also starts the pictures' library
	folder := photos.In(w.DataDir)
	if err := os.MkdirAll(folder.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := strings.Repeat("b", 32) + ".jpg"
	if err := os.WriteFile(filepath.Join(folder.Dir, name), apitest.JPEG(400, 300, 0, false), 0o644); err != nil {
		t.Fatal(err)
	}
	photos.ReadFile(func(path string) ([]byte, error) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	})
	t.Cleanup(func() { photos.ReadFile(nil) })
	if _, found, err := folder.Card(t.Context(), name); found || err != nil {
		t.Fatalf("found %v, err %v", found, err)
	}
}
