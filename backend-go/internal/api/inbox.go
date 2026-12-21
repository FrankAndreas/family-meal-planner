package api

// The recipe inbox (inbox_api.py): mails from the Cloudflare Email Worker, pasted links and texts, and scans, waiting for
// a parent. An item's life (statuses and the moves between them) is in package inbox, the import in package importer.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/ai"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/importer"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/inbox"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/memtrim"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/photos"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/swissmilk"
)

const (
	// maxMailBytes is the largest mail and the most pictures of a scan, together (25 MiB).
	maxMailBytes = 25 * 1024 * 1024
	// thumbSide is the longest side of an inbox thumbnail, thumbQuality its JPEG quality.
	thumbSide, thumbQuality = 320, 80
)

// rasterTypes are the pictures served: never SVG, an SVG opened in a tab of its own could run script with the app's login.
var rasterTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true, "image/heic": true, "image/heif": true,
}

// InboxAttachment is schemas.Attachment: a part of a mail, from its MIME structure (not decoded).
type InboxAttachment struct {
	Index int64  `json:"index"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Size  int64  `json:"size"`
}

// InboxItemOut is schemas.InboxItemOut.
type InboxItemOut struct {
	ID          int64             `json:"id"`
	Kind        string            `json:"kind" enum:"mail,url,scan,text"`
	Status      string            `json:"status" enum:"waiting,processing,draft,failed,done"`
	UserName    *string           `json:"user_name" nullable:"true"`
	FromAddr    string            `json:"from_addr"`
	Subject     string            `json:"subject"`
	URL         *string           `json:"url" nullable:"true"`
	ReceivedAt  string            `json:"received_at" format:"date-time"`
	Attachments []InboxAttachment `json:"attachments"`
	Error       *string           `json:"error" nullable:"true"`
	RecipeID    *int64            `json:"recipe_id" nullable:"true"`
}

// InboxItemDetail is schemas.InboxItemDetail.
type InboxItemDetail struct {
	InboxItemOut
	Draft any     `json:"draft" nullable:"true"`
	AiRaw *string `json:"ai_raw" nullable:"true"`
	// A pasted text, as it was pasted
	Text *string `json:"text" nullable:"true"`
}

// TextIn is schemas.TextIn: a recipe's text pasted in (a Facebook post's caption), with where it came from.
type TextIn struct {
	Text string `json:"text"`
	// Only kept as the recipe's source, never fetched
	URL *string `json:"url,omitempty" nullable:"true"`
}

type itemRow = q.InboxItemWithUserRow

func (s *server) itemOut(row itemRow) InboxItemOut {
	item := row.InboxItem
	status, code := inbox.Shown(item, s.Now())
	out := InboxItemOut{
		ID: item.ID, Kind: item.Kind, Status: status, FromAddr: item.FromAddr, Subject: item.Subject, Error: code,
		ReceivedAt: isoformat(item.ReceivedAt.Time), Attachments: []InboxAttachment{},
	}
	if row.UserName.Valid {
		out.UserName = &row.UserName.String
	}
	if item.Url.Valid {
		out.URL = &item.Url.String
	}
	if item.RecipeID.Valid {
		out.RecipeID = &item.RecipeID.Int64
	}
	_ = decodeJSON(item.Attachments, &out.Attachments)
	if out.Attachments == nil {
		out.Attachments = []InboxAttachment{}
	}
	return out
}

// rawBody reads a request's body, at most limit bytes; tooBig when there is more (only one byte past the limit is read).
func rawBody(r *http.Request, limit int64) (body []byte, tooBig bool, err error) {
	body, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
	return body, int64(len(body)) > limit, err
}

// sameSecret compares in constant time: both are hashed first, so even their lengths are not told by the time it takes.
func sameSecret(given, secret string) bool {
	a, b := sha256.Sum256([]byte(given)), sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// webTitle is _title: the pasted text's first line, cut to fit.
func textTitle(text string) string {
	first := ""
	for _, line := range mail.SplitLines(text) {
		if l := pytext.Strip(line); l != "" {
			first = l
			break
		}
	}
	if title := mail.Clean(first, 120); title != "" {
		return title
	}
	return "Text"
}

func (s *server) location() *time.Location {
	if s.Settings.Location != nil {
		return s.Settings.Location
	}
	return time.UTC
}

// itemFor is the item as a person sees it, read just after it was added.
func (s *server) itemFor(ctx context.Context, id int64) (InboxItemOut, error) {
	row, err := q.New(s.DB).InboxItemWithUser(ctx, id)
	if err != nil {
		return InboxItemOut{}, err
	}
	return s.itemOut(row), nil
}

// add is _add: a new item from someone in the family; a parent's is read right away. The answer is made before the
// import starts, so it says what the item was when it was added.
func (s *server) addItem(ctx context.Context, item inbox.New, raw []byte) (InboxItemOut, error) {
	me := auth.FromContext(ctx)
	ctx = context.WithoutCancel(ctx)
	id, released, err := inbox.Add(ctx, s.DB, inbox.In(s.Settings.DataDir), me, item, raw, s.Now())
	if err != nil {
		return InboxItemOut{}, err
	}
	out, err := s.itemFor(ctx, id)
	if err != nil {
		return InboxItemOut{}, err
	}
	if released {
		s.Importer.Start(id, me.ID)
	}
	return out, nil
}

func (s *server) registerInbox() {
	tags := []string{"inbox"}
	files := func() inbox.Folder { return inbox.In(s.Settings.DataDir) }

	// Without a login: the Cloudflare Email Worker sends the mail with a shared secret
	huma.Register(s.api, huma.Operation{
		OperationID: "receive_mail", Method: http.MethodPost, Path: "/api/inbound", Tags: tags, Summary: "Receive Mail",
		Description: "Called by the Cloudflare Email Worker with the raw mail; protected by a shared secret, not a login.",
		RequestBody: &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{"message/rfc822": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}},
	}, func(ctx context.Context, in *struct {
		Secret string `header:"X-Inbound-Secret"`
	}) (*struct {
		Body struct {
			Status string `json:"status"`
			ID     *int64 `json:"id,omitempty"`
		}
	}, error) {
		secret := s.Settings.InboundSecret
		if secret == "" {
			return nil, apierr.New(http.StatusServiceUnavailable, "inbound_off", nil)
		}
		if !sameSecret(in.Secret, secret) {
			slog.Warn("/inbound: wrong or missing secret")
			return nil, apierr.New(http.StatusUnauthorized, "inbound_wrong_secret", nil)
		}
		r := request(ctx)
		// The mail is read whatever becomes of it (stored, refused, a duplicate): the memory it took goes back
		defer memtrim.Soon()
		if r.ContentLength > maxMailBytes {
			return nil, apierr.New(http.StatusRequestEntityTooLarge, "inbound_too_big", nil)
		}
		raw, tooBig, err := rawBody(r, maxMailBytes)
		if err != nil {
			return nil, apierr.New(http.StatusBadRequest, "There was an error parsing the body", nil)
		}
		if tooBig {
			return nil, apierr.New(http.StatusRequestEntityTooLarge, "inbound_too_big", nil)
		}
		// A write finishes when the client hangs up
		ctx = context.WithoutCancel(ctx)
		summary := mail.Summarize(raw)
		attachments, err := stored.Dumps(summary.Attachments)
		if err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				Status string `json:"status"`
				ID     *int64 `json:"id,omitempty"`
			}
		}{}
		var id int64
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			// The address the person confirmed in the family hub, and only theirs: one that two people have is nobody's. A
			// person the hub no longer lists sends nothing in
			var senders []q.User
			if summary.From != "" {
				var err error
				if senders, err = tx.ActiveUsersByEmail(ctx, sql.NullString{String: summary.From, Valid: true}); err != nil {
					return err
				}
			}
			if len(senders) != 1 {
				return apierr.New(http.StatusForbidden, "inbound_sender_unknown", nil)
			}
			if _, err := tx.InboxItemIDByMessageID(ctx, sql.NullString{String: summary.MessageID, Valid: true}); err == nil {
				return errDuplicate
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			var err error
			id, err = tx.InsertInboxItem(ctx, q.InsertInboxItemParams{
				Kind: inbox.KindMail, Status: inbox.Waiting, UserID: sql.NullInt64{Int64: senders[0].ID, Valid: true},
				FromAddr: summary.From, Subject: summary.Subject, MessageID: sql.NullString{String: summary.MessageID, Valid: true},
				ReceivedAt: stored.Time{Time: s.Now()}, Attachments: attachments, Size: int64(len(raw)),
			})
			return err
		})
		var refused *apierr.Error
		switch {
		case errors.Is(err, errDuplicate):
			out.Body.Status = "duplicate"
			return out, nil
		case errors.As(err, &refused):
			// Neither the sender nor the content goes into the log
			slog.Warn("/inbound: mail from an address no one confirmed in the family hub refused")
			return nil, err
		case err != nil:
			return nil, err
		}
		// The file is written once the row is in, never inside the transaction; without it the row goes again
		if err := files().WriteRaw(id, raw); err != nil {
			_ = db.InTx(ctx, s.DB, func(tx *q.Queries) error { return tx.DeleteInboxItem(ctx, id) })
			return nil, err
		}
		slog.Info("/inbound: mail stored in the inbox")
		out.Body.Status, out.Body.ID = "stored", &id
		return out, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "list_items", Method: http.MethodGet, Path: "/api/inbox", Tags: tags, Summary: "List Items",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []InboxItemOut }, error) {
		rows, err := s.unfinished(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]InboxItemOut, len(rows))
		for i, row := range rows {
			out[i] = s.itemOut(row)
		}
		return &struct{ Body []InboxItemOut }{out}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "count_items", Method: http.MethodGet, Path: "/api/inbox/count", Tags: tags, Summary: "Count Items",
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Waiting int `json:"waiting"`
		}
	}, error) {
		rows, err := s.unfinished(ctx)
		out := &struct {
			Body struct {
				Waiting int `json:"waiting"`
			}
		}{}
		out.Body.Waiting = len(rows)
		return out, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "discard_item", Method: http.MethodDelete, Path: "/api/inbox/{item_id}", Tags: tags,
		Summary: "Discard Item", DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *itemPath) (*struct{}, error) {
		me := auth.FromContext(ctx)
		ctx = context.WithoutCancel(ctx)
		err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			item, err := inbox.Visible(ctx, tx, in.ItemID, me)
			if err != nil {
				return err
			}
			return tx.DeleteInboxItem(ctx, item.ID)
		})
		if err != nil {
			return nil, apierr.Answer(err)
		}
		files().Remove(in.ItemID)
		return &struct{}{}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "add_url", Method: http.MethodPost, Path: "/api/inbox/urls", Tags: tags, Summary: "Add Url",
		Description: "A link found while browsing. A parent's paste is the release: it is processed right away.", DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct{ Body UrlIn }) (*struct{ Body InboxItemOut }, error) {
		link, err := validateURL(in.Body)
		if err != nil {
			return nil, err
		}
		// A Swissmilk recipe already on its way in (a double tap on "Übernehmen", another language's page): that one
		if number, ok := swissmilk.RecipeID(link); ok {
			open, err := q.New(s.DB).OpenURLItems(ctx, stored.NullTime{V: inbox.OpenCutoff(s.Now()), Valid: true})
			if err != nil {
				return nil, err
			}
			for _, item := range open {
				if n, ok := swissmilk.RecipeID(item.Url.String); ok && n == number {
					out, err := s.itemFor(ctx, item.ID)
					return &struct{ Body InboxItemOut }{out}, err
				}
			}
		}
		subject, _ := importer.Hostname(link)
		if subject == "" {
			subject = link
		}
		out, err := s.addItem(ctx, inbox.New{Kind: inbox.KindURL, Subject: subject, URL: &link, Attachments: "[]"}, nil)
		return &struct{ Body InboxItemOut }{out}, err
	})

	// The files are read by the handler itself, as the photo's are
	doc := s.api.OpenAPI()
	loggedIn(s, huma.Operation{
		OperationID: "add_scan", Method: http.MethodPost, Path: "/api/inbox/scans", Tags: tags, Summary: "Add Scan",
		Description:   "Photos of one recipe taken in the app (the back of a pack, a cookbook page). Kept as a mail with the photos attached, so it is processed and shown like one. A parent's scan is the release: it is read right away.",
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body InboxItemOut }, error) {
		pictures, err := readScan(request(ctx))
		if err != nil {
			return nil, err
		}
		if len(pictures) > ai.MaxImages {
			return nil, apierr.New(http.StatusBadRequest, "scan_too_many", nil)
		}
		var attached []mail.File
		total := 0
		for n, p := range pictures {
			if !rasterTypes[p.kind] {
				return nil, apierr.New(http.StatusBadRequest, "scan_not_image", nil)
			}
			total += len(p.data)
			if total > maxMailBytes {
				return nil, apierr.New(http.StatusRequestEntityTooLarge, "scan_too_big", nil)
			}
			attached = append(attached, mail.File{Data: p.data, Type: p.kind, Name: "scan-" + itoa64(int64(n+1)) + "." + strings.SplitN(p.kind, "/", 2)[1]})
		}
		now := s.Now()
		raw := mail.Build(now.In(s.location()).Format("Scan 02.01.2006 15:04"), "scan.invalid", "", now, attached)
		summary := mail.Summarize(raw)
		attachments, err := stored.Dumps(summary.Attachments)
		if err != nil {
			return nil, err
		}
		out, err := s.addItem(ctx, inbox.New{
			Kind: inbox.KindScan, Subject: summary.Subject, MessageID: &summary.MessageID, Attachments: attachments, Size: int64(len(raw)),
		}, raw)
		memtrim.Soon()
		return &struct{ Body InboxItemOut }{out}, err
	})
	doc.Paths["/api/inbox/scans"].Post.RequestBody = &huma.RequestBody{
		Required: true, Content: map[string]*huma.MediaType{
			"multipart/form-data": {Schema: doc.Components.Schemas.Schema(reflectTypeOf[scanForm](), true, "")},
		},
	}

	loggedIn(s, huma.Operation{
		OperationID: "add_text", Method: http.MethodPost, Path: "/api/inbox/texts", Tags: tags, Summary: "Add Text",
		Description:   "A recipe's text pasted in (a Facebook post's caption), with the link it came from. Kept as a mail with only that text, so it is processed and shown like one; the link is never fetched (Facebook shows nothing without a login), only kept as the source. A parent's paste is the release: it is read right away.",
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct{ Body TextIn }) (*struct{ Body InboxItemOut }, error) {
		text, link, err := validateText(in.Body)
		if err != nil {
			return nil, err
		}
		now := s.Now()
		title := textTitle(text)
		raw := mail.Build(title, "text.invalid", text, now, nil)
		id := mail.Summarize(raw).MessageID
		out, err := s.addItem(ctx, inbox.New{
			Kind: inbox.KindText, Subject: title, URL: link, MessageID: &id, Attachments: "[]", Size: int64(len(raw)),
		}, raw)
		return &struct{ Body InboxItemOut }{out}, err
	})

	loggedIn(s, huma.Operation{
		OperationID: "read_item", Method: http.MethodGet, Path: "/api/inbox/{item_id}", Tags: tags, Summary: "Read Item",
	}, func(ctx context.Context, in *itemPath) (*struct{ Body InboxItemDetail }, error) {
		tx := q.New(s.DB)
		if _, err := inbox.Visible(ctx, tx, in.ItemID, auth.FromContext(ctx)); err != nil {
			return nil, apierr.Answer(err)
		}
		row, err := tx.InboxItemWithUser(ctx, in.ItemID)
		if err != nil {
			return nil, err
		}
		item := row.InboxItem
		out := InboxItemDetail{InboxItemOut: s.itemOut(row)}
		if item.Draft.Valid {
			out.Draft = rawJSON(item.Draft.String)
		}
		if item.AiRaw.Valid {
			out.AiRaw = &item.AiRaw.String
		}
		if item.Kind == inbox.KindText {
			// Its file gone (a database restored without the inbox folder): the item and its draft still open
			if raw, err := files().ReadRaw(item.ID); err == nil {
				text := mail.Read(raw).Text
				out.Text = &text
			}
		}
		return &struct{ Body InboxItemDetail }{out}, nil
	})

	parentOnly(s, huma.Operation{
		OperationID: "process_item", Method: http.MethodPost, Path: "/api/inbox/{item_id}/process", Tags: tags,
		Summary: "Process Item", Description: "The release: only now is the mail read, are links fetched and may the AI see it.",
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *itemPath) (*struct{ Body InboxItemOut }, error) {
		me := auth.FromContext(ctx)
		ctx = context.WithoutCancel(ctx)
		if _, err := inbox.Visible(ctx, q.New(s.DB), in.ItemID, me); err != nil {
			return nil, apierr.Answer(err)
		}
		if err := inbox.Release(ctx, s.DB, in.ItemID, s.Now()); err != nil {
			return nil, apierr.Answer(err)
		}
		out, err := s.itemFor(ctx, in.ItemID)
		if err != nil {
			return nil, err
		}
		s.Importer.Start(in.ItemID, me.ID)
		return &struct{ Body InboxItemOut }{out}, nil
	})

	imageResponse := map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/*": {Schema: &huma.Schema{}}}}}
	loggedIn(s, huma.Operation{
		OperationID: "read_attachment", Method: http.MethodGet, Path: "/api/inbox/{item_id}/attachments/{index}", Tags: tags,
		Summary: "Read Attachment", Description: "One image of a mail, decoded because a person opened it (no AI, nothing leaves the NAS).",
		Responses: imageResponse,
	}, func(ctx context.Context, in *attachmentPath) (*huma.StreamResponse, error) {
		item, err := inbox.Visible(ctx, q.New(s.DB), in.ItemID, auth.FromContext(ctx))
		if err != nil {
			return nil, apierr.Answer(err)
		}
		kind, data, err := s.imageAttachment(item, in.Index)
		if err != nil {
			return nil, err
		}
		return &huma.StreamResponse{Body: func(ctx huma.Context) {
			ctx.SetHeader("Content-Type", kind)
			ctx.SetHeader("Content-Length", itoa64(int64(len(data))))
			_, _ = ctx.BodyWriter().Write(data)
		}}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "read_thumbnail", Method: http.MethodGet, Path: "/api/inbox/{item_id}/attachments/{index}/thumb", Tags: tags,
		Summary: "Read Thumbnail", Responses: map[string]*huma.Response{"200": {Description: "The thumbnail", Content: map[string]*huma.MediaType{"image/jpeg": {Schema: &huma.Schema{}}}}},
	}, func(ctx context.Context, in *attachmentPath) (*huma.StreamResponse, error) {
		item, err := inbox.Visible(ctx, q.New(s.DB), in.ItemID, auth.FromContext(ctx))
		if err != nil {
			return nil, apierr.Answer(err)
		}
		path := files().ThumbPath(item.ID, int(in.Index))
		if !isRegular(path) {
			_, data, err := s.imageAttachment(item, in.Index)
			if err != nil {
				return nil, err
			}
			thumb, err := photos.Downscale(ctx, data, thumbSide, thumbQuality)
			memtrim.Soon()
			if errors.Is(err, photos.ErrUnreadable) {
				return nil, apierr.NotFound("attachment_not_found")
			}
			if err != nil {
				return nil, err
			}
			if err := files().WriteThumb(item.ID, int(in.Index), thumb); err != nil {
				return nil, err
			}
		}
		return sendFile(path, "image/jpeg", "")
	})

	parentOnly(s, huma.Operation{
		OperationID: "read_raw", Method: http.MethodGet, Path: "/api/inbox/{item_id}/raw", Tags: tags, Summary: "Read Raw",
		Description: "The mail as it arrived (part of the original of an imported recipe).",
		Responses:   map[string]*huma.Response{"200": {Description: "The mail", Content: map[string]*huma.MediaType{"message/rfc822": {Schema: &huma.Schema{}}}}},
	}, func(ctx context.Context, in *itemPath) (*huma.StreamResponse, error) {
		item, err := inbox.Visible(ctx, q.New(s.DB), in.ItemID, auth.FromContext(ctx))
		if err != nil {
			return nil, apierr.Answer(err)
		}
		if item.Kind != inbox.KindMail {
			return nil, apierr.NotFound("attachment_not_found")
		}
		return sendFile(files().RawPath(item.ID), "message/rfc822", "rezept-"+itoa64(item.ID)+".eml")
	})
}

var errDuplicate = errors.New("duplicate mail")

type itemPath struct {
	ItemID int64 `path:"item_id"`
}

type attachmentPath struct {
	ItemID int64 `path:"item_id"`
	Index  int64 `path:"index"`
}

type scanForm struct {
	Files []string `json:"files" format:"binary"`
}

// rawJSON is stored JSON as the answer's value: sent as it is.
type rawJSON string

// MarshalJSON implements json.Marshaler.
func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

// unfinished is _unfinished: not yet a recipe: all for a parent, a child's own for a child; newest first.
func (s *server) unfinished(ctx context.Context) ([]itemRow, error) {
	me := auth.FromContext(ctx)
	tx := q.New(s.DB)
	var out []itemRow
	if me.IsParent() {
		rows, err := tx.UnfinishedInboxItems(ctx)
		for _, r := range rows {
			out = append(out, itemRow(r))
		}
		return out, err
	}
	rows, err := tx.UnfinishedInboxItemsOf(ctx, sql.NullInt64{Int64: me.ID, Valid: true})
	for _, r := range rows {
		out = append(out, itemRow(r))
	}
	return out, err
}

// imageAttachment is _image_attachment: a picture of a mail or scan, or 404 attachment_not_found (also when the mail's
// file is gone).
func (s *server) imageAttachment(item q.InboxItem, index int64) (string, []byte, error) {
	notFound := apierr.NotFound("attachment_not_found")
	if item.Kind != inbox.KindMail && item.Kind != inbox.KindScan || index < 0 || index > 1<<31 {
		return "", nil, notFound
	}
	raw, err := inbox.In(s.Settings.DataDir).ReadRaw(item.ID)
	if err != nil {
		return "", nil, notFound
	}
	kind, data, ok := mail.Attachment(raw, int(index))
	if !ok || !rasterTypes[kind] {
		return "", nil, notFound
	}
	return kind, data, nil
}

// scanPicture is one file of a scan's form.
type scanPicture struct {
	kind string
	data []byte
}

// readScan reads the form's files as it streams in: at most the limit of the whole form is kept.
func readScan(r *http.Request) ([]scanPicture, error) {
	missing := &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{
		{Type: "missing", Loc: []any{"body", "files"}, Msg: "Field required"},
	}}
	tooBig := apierr.New(http.StatusRequestEntityTooLarge, "scan_too_big", nil)
	if r.ContentLength > maxForm {
		return nil, tooBig
	}
	body := http.MaxBytesReader(nil, r.Body, maxForm)
	r.Body = body
	// Also after a refusal the rest is read, for a client that sends its whole request before it looks at the answer
	defer io.Copy(io.Discard, body)
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, missing
	}
	var pictures []scanPicture
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				return nil, tooBig
			}
			return nil, apierr.New(http.StatusBadRequest, "There was an error parsing the body", nil)
		}
		if part.FormName() != "files" || part.FileName() == "" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, maxMailBytes+1))
		if err != nil {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				return nil, tooBig
			}
			return nil, apierr.New(http.StatusBadRequest, "There was an error parsing the body", nil)
		}
		pictures = append(pictures, scanPicture{strings.ToLower(part.Header.Get("Content-Type")), data})
	}
	if len(pictures) == 0 {
		return nil, missing
	}
	return pictures, nil
}

// validateText is TextIn: the text stripped, 1 to 20,000 characters; the link stripped, at most 1,000, a web link if there
// is one (a blank one is none).
func validateText(in TextIn) (text string, link *string, err error) {
	var bad invalid
	text = pytext.Strip(in.Text)
	bad.length(text, 1, 20_000, "text")
	if in.URL != nil {
		u := pytext.Strip(*in.URL)
		bad.length(u, 0, 1000, "url")
		if len(bad) == 0 && u != "" {
			if !webLink(u) {
				bad.valueError("not_a_web_link", "url")
			}
			link = &u
		}
	}
	return text, link, bad.err()
}

func isRegular(path string) bool {
	f, err := openRegular(path)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// sendFile answers a file as Starlette's FileResponse does: its type, Last-Modified and ETag; a conditional request gets
// a 304, a range the part. A name makes it a download.
func sendFile(path, contentType, name string) (*huma.StreamResponse, error) {
	file, err := openRegular(path)
	if err != nil {
		return nil, apierr.NotFound("attachment_not_found")
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		defer file.Close()
		r, w := unwrap(ctx)
		h := w.Header()
		h.Set("Content-Type", contentType)
		if name != "" {
			h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
		}
		h.Set("Etag", photoETag(info))
		serveContent(w, r, info.ModTime(), file)
	}}, nil
}
