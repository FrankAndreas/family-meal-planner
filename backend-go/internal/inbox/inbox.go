// Package inbox is an inbox item's life, the moves in one place (inbox.py):
//   - Add: a child's item waits for a parent; a parent's is released at once;
//   - Release (a parent): anything not processing or done becomes processing (the inbox offers it for waiting and failed;
//     a draft released again is read anew);
//   - Fail / Finish (the importer): failed / draft, whatever the status meanwhile (not checked);
//   - SavedAs (saving the draft as a recipe): draft becomes done.
//
// Processing that never ended (the backend restarted meanwhile) is stuck after StuckAfter: worked out when read, so
// looking at the inbox writes nothing. A stuck item is shown as failed (Shown), no longer counts as open (OpenURLItems),
// and can be released again.
package inbox

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/people"
)

// The statuses and kinds, as they are stored.
const (
	Waiting    = "waiting"
	Processing = "processing"
	Draft      = "draft"
	Failed     = "failed"
	Done       = "done"

	KindMail = "mail"
	KindURL  = "url"
	KindScan = "scan"
	KindText = "text"
)

// StuckAfter is how long an item may be processing before it counts as cut off.
const StuckAfter = 10 * time.Minute

// ErrItemBusy is ItemBusy: the item is being read, or done (409 item_busy).
func ErrItemBusy() *apierr.Refused {
	return &apierr.Refused{Code: "item_busy", Status: http.StatusConflict}
}

// ErrDraftNotReady is DraftNotReady: only a draft can be saved as a recipe (400 draft_not_ready).
func ErrDraftNotReady() *apierr.Refused { return apierr.Refuse("draft_not_ready", nil) }

// New is an item to add.
type New struct {
	Kind, Subject, FromAddr string
	URL, MessageID          *string
	// Attachments is the stored JSON list
	Attachments string
	Size        int64
}

func nullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}

// Add stores a new item from the person, with its mail (raw) if it has one, in the folder. It answers the id, and whether the
// item was released (a parent's): then the caller starts the importer. The file is written after the row is committed,
// never inside the transaction; if it can't be written the row goes again.
func Add(ctx context.Context, conn *sql.DB, files Folder, user *people.User, item New, raw []byte, now time.Time) (id int64, released bool, err error) {
	released = user.IsParent()
	status := Waiting
	var since stored.NullTime
	if released {
		status, since = Processing, stored.NullTime{V: stored.Time{Time: now}, Valid: true}
	}
	err = db.InTx(ctx, conn, func(tx *q.Queries) error {
		var err error
		id, err = tx.InsertInboxItem(ctx, q.InsertInboxItemParams{
			Kind: item.Kind, Status: status, UserID: sql.NullInt64{Int64: user.ID, Valid: true}, FromAddr: item.FromAddr,
			Subject: item.Subject, Url: nullString(item.URL), MessageID: nullString(item.MessageID),
			ReceivedAt: stored.Time{Time: now}, Attachments: item.Attachments, Size: item.Size, ProcessingSince: since,
		})
		return err
	})
	if err != nil {
		return 0, false, err
	}
	// Thumbnails an earlier item with this id left (a database restored, the folder not) are not this item's; the id is
	// known only now, and files are never touched inside the transaction
	files.RemoveThumbs(id)
	if raw != nil {
		if err := files.WriteRaw(id, raw); err != nil {
			_ = db.InTx(ctx, conn, func(tx *q.Queries) error { return tx.DeleteInboxItem(ctx, id) })
			return 0, false, err
		}
	}
	return id, released, nil
}

// Release is a parent's go: only now is it read, are links fetched and may the AI see it. An item being read (not stuck) or
// done is busy.
func Release(ctx context.Context, conn *sql.DB, id int64, now time.Time) error {
	return db.InTx(ctx, conn, func(tx *q.Queries) error {
		item, err := tx.InboxItemByID(ctx, id)
		if err != nil {
			return err
		}
		if item.Status == Done || item.Status == Processing && !Stuck(item, now) {
			return ErrItemBusy()
		}
		return tx.ReleaseInboxItem(ctx, q.ReleaseInboxItemParams{ProcessingSince: stored.NullTime{V: stored.Time{Time: now}, Valid: true}, ID: id})
	})
}

// Fail ends the processing with an error code, whatever the status meanwhile.
func Fail(ctx context.Context, conn *sql.DB, id int64, code string) error {
	return db.InTx(ctx, conn, func(tx *q.Queries) error {
		return tx.FailInboxItem(ctx, q.FailInboxItemParams{Error: sql.NullString{String: code, Valid: true}, ID: id})
	})
}

// Finish ends the processing with a draft (JSON as Python writes it) and the AI's raw answer ("" for none).
func Finish(ctx context.Context, conn *sql.DB, id int64, draft string, raw *string) error {
	return db.InTx(ctx, conn, func(tx *q.Queries) error {
		return tx.FinishInboxItem(ctx, q.FinishInboxItemParams{Draft: sql.NullString{String: draft, Valid: true}, AiRaw: nullString(raw), ID: id})
	})
}

// CheckDraft: only a draft can be saved as a recipe.
func CheckDraft(item q.InboxItem) error {
	if item.Status != Draft {
		return ErrDraftNotReady()
	}
	return nil
}

// Stuck says whether the item has been processing for longer than StuckAfter.
func Stuck(item q.InboxItem, now time.Time) bool {
	return item.Status == Processing && item.ProcessingSince.Valid && item.ProcessingSince.V.Time.Before(now.Add(-StuckAfter))
}

// Shown is the status and error a person sees: a stuck item as failed.
func Shown(item q.InboxItem, now time.Time) (status string, errorCode *string) {
	if Stuck(item, now) {
		code := "ai_failed"
		return Failed, &code
	}
	if item.Error.Valid {
		return item.Status, &item.Error.String
	}
	return item.Status, nil
}

// OpenCutoff is the time before which a processing item counts as stuck, for OpenURLItems.
func OpenCutoff(now time.Time) stored.Time { return stored.Time{Time: now.Add(-StuckAfter)} }

// Visible is an item the person may see (User.may_see), or 404 item_not_found.
func Visible(ctx context.Context, tx *q.Queries, id int64, user *people.User) (q.InboxItem, error) {
	item, err := tx.InboxItemByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !user.MaySee(item.UserID) {
		return q.InboxItem{}, apierr.Missing("item_not_found", nil)
	}
	return item, err
}
