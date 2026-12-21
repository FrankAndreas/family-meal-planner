package photos_test

import (
	"context"
	"errors"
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

// An upload whose client hangs up before its turn leaves with the context's error, without the picture slot, and its
// place in the queue is free again. (That a hang-up ends the wait for a slot another picture holds is the shared
// pictures module's own test: from here, which picture reaches the slot first can't be told, as a small JPEG decodes in
// a few milliseconds.)
func TestAnUploadCancelledWhileQueuedLeavesTheQueue(t *testing.T) {
	w := apitest.New(t)
	folder := photos.In(w.DataDir)
	big := apitest.JPEG(7000, 7000, 0, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	leave, err := photos.Enter()
	if err != nil {
		t.Fatal(err)
	}
	_, err = folder.Store(ctx, big)
	leave()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(folder.Dir); len(entries) != 0 {
		t.Fatalf("files written: %v", entries)
	}
	// Its place is free again: the limit takes four at once and refuses the fifth
	var leaves []func()
	for i := 0; i < 4; i++ {
		leave, err := photos.Enter()
		if err != nil {
			t.Fatalf("place %d: %v", i, err)
		}
		leaves = append(leaves, leave)
	}
	if _, err := photos.Enter(); !errors.Is(err, photos.ErrBusy) {
		t.Fatalf("fifth: %v", err)
	}
	for _, leave := range leaves {
		leave()
	}
}
