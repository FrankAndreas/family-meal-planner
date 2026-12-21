package inbox_test

// tests/test_inbox_rules.py: an inbox item's life in one place, who may see what, and the files.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	_ "image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/inbox"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail/mailtest"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
)

var ctx = context.Background()

type world struct {
	t             *testing.T
	conn          *sql.DB
	files         inbox.Folder
	parent, child *auth.User
	now           time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	w := &world{t: t, conn: conn, files: inbox.In(t.TempDir()), now: time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
	user := func(id int64, name, role string) *auth.User {
		if _, err := conn.Exec(`INSERT INTO users (id, name, name_key, role, is_active, created_at) VALUES (?, ?, ?, ?, 1, ?)`,
			id, name, name, role, stored.Time{Time: w.now}); err != nil {
			t.Fatal(err)
		}
		u, err := q.New(conn).UserByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return &auth.User{User: u}
	}
	w.parent, w.child = user(1, "Admin", "PARENT"), user(2, "Lena", "CHILD")
	return w
}

func (w *world) item(id int64) q.InboxItem {
	w.t.Helper()
	item, err := q.New(w.conn).InboxItemByID(ctx, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return item
}

func (w *world) add(user *auth.User, kind string, raw []byte) (int64, bool) {
	w.t.Helper()
	subject := "x"
	id, released, err := inbox.Add(ctx, w.conn, w.files, user, inbox.New{Kind: kind, Subject: subject, Attachments: "[]"}, raw, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	return id, released
}

func TestParentAndChild(t *testing.T) {
	w := newWorld(t)
	if !w.parent.IsParent() || w.child.IsParent() {
		t.Fatal("roles")
	}
	none, other := sql.NullInt64{}, sql.NullInt64{Int64: w.parent.ID, Valid: true}
	own := sql.NullInt64{Int64: w.child.ID, Valid: true}
	if !w.parent.MaySee(own) || !w.parent.MaySee(none) || !w.child.MaySee(own) || w.child.MaySee(other) || w.child.MaySee(none) {
		t.Fatal("who may see what")
	}
}

func TestStatusesAreTheStoredWords(t *testing.T) {
	if got := []string{inbox.Waiting, inbox.Processing, inbox.Draft, inbox.Failed, inbox.Done}; got[0] != "waiting" || got[1] != "processing" || got[2] != "draft" || got[3] != "failed" || got[4] != "done" {
		t.Fatal(got)
	}
	if got := []string{inbox.KindMail, inbox.KindURL, inbox.KindScan, inbox.KindText}; got[0] != "mail" || got[1] != "url" || got[2] != "scan" || got[3] != "text" {
		t.Fatal(got)
	}
}

func TestAParentsItemIsReleasedAtOnceAChildsWaits(t *testing.T) {
	w := newWorld(t)
	mine, released := w.add(w.parent, inbox.KindText, []byte("raw mail"))
	item := w.item(mine)
	if !released || item.Status != inbox.Processing || !item.ProcessingSince.Valid || item.UserID.Int64 != w.parent.ID {
		t.Fatalf("%+v", item)
	}
	if got, err := w.files.ReadRaw(mine); err != nil || string(got) != "raw mail" {
		t.Fatalf("%q %v", got, err)
	}
	theirs, released := w.add(w.child, inbox.KindURL, nil)
	item = w.item(theirs)
	if released || item.Status != inbox.Waiting || item.ProcessingSince.Valid {
		t.Fatalf("%+v", item)
	}
}

func TestReleaseOnlyWhatIsntBusyOrDone(t *testing.T) {
	w := newWorld(t)
	id, _ := w.add(w.child, inbox.KindURL, nil)
	for _, busy := range []string{inbox.Processing, inbox.Done} {
		w.conn.Exec(`UPDATE inbox_items SET status = ?, processing_since = ? WHERE id = ?`, busy, stored.Time{Time: w.now}, id)
		var refused *apierr.Refused
		if err := inbox.Release(ctx, w.conn, id, w.now); !errors.As(err, &refused) || refused.Code != "item_busy" || refused.Status != http.StatusConflict {
			t.Fatalf("%s: %v", busy, err)
		}
	}
	w.conn.Exec(`UPDATE inbox_items SET status = 'failed', error = 'ai_failed' WHERE id = ?`, id)
	if err := inbox.Release(ctx, w.conn, id, w.now); err != nil {
		t.Fatal(err)
	}
	if item := w.item(id); item.Status != inbox.Processing || item.Error.Valid || !item.ProcessingSince.Valid {
		t.Fatalf("%+v", item)
	}
}

func TestProcessingEndsInADraftOrFailed(t *testing.T) {
	w := newWorld(t)
	id, _ := w.add(w.parent, inbox.KindURL, nil)
	if err := inbox.Fail(ctx, w.conn, id, "nothing_found"); err != nil {
		t.Fatal(err)
	}
	if item := w.item(id); item.Status != inbox.Failed || item.Error.String != "nothing_found" || item.ProcessingSince.Valid {
		t.Fatalf("%+v", item)
	}
	if err := inbox.Release(ctx, w.conn, id, w.now); err != nil {
		t.Fatal(err)
	}
	raw := "raw answer"
	if err := inbox.Finish(ctx, w.conn, id, `{"title": "Risotto"}`, &raw); err != nil {
		t.Fatal(err)
	}
	if item := w.item(id); item.Status != inbox.Draft || item.Error.Valid || item.Draft.String != `{"title": "Risotto"}` || item.AiRaw.String != raw || item.ProcessingSince.Valid {
		t.Fatalf("%+v", item)
	}
}

func TestOnlyADraftBecomesARecipe(t *testing.T) {
	w := newWorld(t)
	id, _ := w.add(w.parent, inbox.KindURL, nil)
	var refused *apierr.Refused
	if err := inbox.CheckDraft(w.item(id)); !errors.As(err, &refused) || refused.Code != "draft_not_ready" || refused.Status != http.StatusBadRequest {
		t.Fatal(err)
	}
	if err := inbox.Finish(ctx, w.conn, id, `{"title": "Risotto"}`, nil); err != nil {
		t.Fatal(err)
	}
	if err := inbox.CheckDraft(w.item(id)); err != nil {
		t.Fatal(err)
	}
}

func TestVisibleToItsSenderAndTheParents(t *testing.T) {
	w := newWorld(t)
	id, _ := w.add(w.parent, inbox.KindURL, nil)
	tx := q.New(w.conn)
	if item, err := inbox.Visible(ctx, tx, id, w.parent); err != nil || item.ID != id {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id   int64
		user *auth.User
	}{{id, w.child}, {999, w.parent}} {
		var refused *apierr.Refused
		if _, err := inbox.Visible(ctx, tx, c.id, c.user); !errors.As(err, &refused) || refused.Status != http.StatusNotFound || refused.Code != "item_not_found" {
			t.Fatalf("%v", err)
		}
	}
}

func TestThumbnailIsASmallJPEG(t *testing.T) {
	if err := pictures.Start(); err != nil {
		t.Fatal(err)
	}
	thumb, err := photos.Downscale(ctx, mailtest.Sized(1200, 800), 320, 80)
	if err != nil {
		t.Fatal(err)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || format != "jpeg" || max(config.Width, config.Height) != 320 {
		t.Fatalf("%v %s %v", config, format, err)
	}
	if _, err := photos.Downscale(ctx, []byte("not a picture"), 320, 80); !errors.Is(err, photos.ErrUnreadable) {
		t.Fatal(err)
	}
}

func (w *world) stuck() int64 {
	id, _ := w.add(w.parent, inbox.KindURL, nil)
	w.conn.Exec(`UPDATE inbox_items SET processing_since = ? WHERE id = ?`, stored.Time{Time: w.now.Add(-inbox.StuckAfter - time.Minute)}, id)
	return id
}

// Stuck is worked out when read: looking at the inbox writes nothing.
func TestStuckShowsAsFailedWithoutWriting(t *testing.T) {
	w := newWorld(t)
	old := w.stuck()
	fresh, _ := w.add(w.parent, inbox.KindURL, nil)
	if status, code := inbox.Shown(w.item(old), w.now); status != inbox.Failed || code == nil || *code != "ai_failed" {
		t.Fatal(status, code)
	}
	if status, code := inbox.Shown(w.item(fresh), w.now); status != inbox.Processing || code != nil {
		t.Fatal(status, code)
	}
	if got := w.item(old); got.Status != inbox.Processing {
		t.Fatalf("%+v", got)
	}
	// Exactly at the limit it is not yet stuck
	w.conn.Exec(`UPDATE inbox_items SET processing_since = ? WHERE id = ?`, stored.Time{Time: w.now.Add(-inbox.StuckAfter)}, fresh)
	if inbox.Stuck(w.item(fresh), w.now) {
		t.Fatal("stuck at exactly 10 minutes")
	}
}

func TestAStuckItemCanBeReleasedAgain(t *testing.T) {
	w := newWorld(t)
	id := w.stuck()
	if err := inbox.Release(ctx, w.conn, id, w.now); err != nil {
		t.Fatal(err)
	}
	if item := w.item(id); item.Status != inbox.Processing || !item.ProcessingSince.V.Time.Equal(w.now) {
		t.Fatalf("%+v", item)
	}
}

func TestAStuckItemNoLongerCountsAsOpen(t *testing.T) {
	w := newWorld(t)
	stuck := w.stuck()
	waiting, _ := w.add(w.child, inbox.KindURL, nil)
	open, err := q.New(w.conn).OpenURLItems(ctx, stored.NullTime{V: inbox.OpenCutoff(w.now), Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != waiting || open[0].ID == stuck {
		t.Fatalf("%+v", open)
	}
}

// The files of an item (its mail, cached thumbnails) are named by its id: a new item must never get the id of one
// discarded before, or it could show that item's files.
func TestAnInboxIDIsNeverUsedTwice(t *testing.T) {
	w := newWorld(t)
	first, _ := w.add(w.parent, inbox.KindURL, nil)
	if err := db.InTx(ctx, w.conn, func(tx *q.Queries) error { return tx.DeleteInboxItem(ctx, first) }); err != nil {
		t.Fatal(err)
	}
	if second, _ := w.add(w.parent, inbox.KindURL, nil); second <= first {
		t.Fatalf("%d after %d", second, first)
	}
}

func TestFilesAreNamedByIDAndRemovedWithTheItem(t *testing.T) {
	w := newWorld(t)
	id, _ := w.add(w.parent, inbox.KindMail, []byte("raw"))
	if err := w.files.WriteThumb(id, 0, []byte("jpg")); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(w.files.RawPath(id)) != "1.eml" || filepath.Base(w.files.ThumbPath(id, 3)) != "1-3.jpg" {
		t.Fatal(w.files.RawPath(id), w.files.ThumbPath(id, 3))
	}
	w.files.Remove(id)
	for _, p := range []string{w.files.RawPath(id), w.files.ThumbPath(id, 0)} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s is still there", p)
		}
	}
}

// A restored database hands an id out again while the folder still has the thumbnails of the item that had it: the new item
// starts without them, and another id's stay.
func TestStaleThumbnailsOfAReusedIdAreRemoved(t *testing.T) {
	w := newWorld(t)
	if err := os.MkdirAll(filepath.Join(w.files.Dir, "thumbs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1-0.jpg", "1-1.jpg", "10-0.jpg"} {
		path := filepath.Join(w.files.Dir, "thumbs", name)
		if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id, _ := w.add(w.parent, inbox.KindURL, nil)
	if id != 1 {
		t.Fatalf("id = %d", id)
	}
	for name, want := range map[string]bool{"1-0.jpg": false, "1-1.jpg": false, "10-0.jpg": true} {
		_, err := os.Stat(filepath.Join(w.files.Dir, "thumbs", name))
		if (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", name, err == nil, want)
		}
	}
}
