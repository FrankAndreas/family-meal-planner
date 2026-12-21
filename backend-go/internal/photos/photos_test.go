package photos_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// An upload that hangs up while it waits for the picture slot leaves the queue at once, and lets go of its place, while
// the picture in the slot goes on.
func TestAnUploadCancelledWhileQueuedLeavesTheQueue(t *testing.T) {
	w := apitest.New(t)
	folder := photos.In(w.DataDir)
	big := apitest.JPEG(7000, 7000, 0, false)
	first := make(chan error, 1)
	leaveFirst, err := photos.Enter()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, err := folder.Store(context.Background(), big)
		leaveFirst()
		first <- err
	}()
	// The second waits behind the first for the slot, and its client hangs up
	ctx, cancel := context.WithCancel(t.Context())
	leaveSecond, err := photos.Enter()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := folder.Store(ctx, big)
		leaveSecond()
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled upload still waits")
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	// Both places are free again: the limit takes four at once and refuses the fifth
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
