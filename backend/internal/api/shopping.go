package api

// The shared shopping list and sending it to Bring! (spec 2026-11-06) (shopping_api.py). Parents only.
//
// The list stores only the parents' decisions (ticked meals, choices per line, free items); every read works the lines
// out from the plan, so amounts follow changes to the plan. A send carries the version the sender saw and is refused when
// the list has changed since, so nothing goes to Bring! that nobody looked at.
//
// Bring! is never called inside a transaction (one database connection): the session is read, Bring! asked, and the
// renewed session written in a transaction of its own.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-meal-planner/backend/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend/internal/bring"
	"github.com/frankandreas/family-meal-planner/backend/internal/db"
	"github.com/frankandreas/family-meal-planner/backend/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend/internal/plan"
	"github.com/frankandreas/family-meal-planner/backend/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend/internal/scaling"
	"github.com/frankandreas/family-meal-planner/backend/internal/settings"
	"github.com/frankandreas/family-meal-planner/backend/internal/shopping"
	"github.com/frankandreas/family-meal-planner/backend/internal/weeks"
)

// BringOut is schemas.BringOut: which account and list the planner sends to; never a password or a token.
type BringOut struct {
	Email    *string `json:"email" nullable:"true"`
	ListUUID *string `json:"list_uuid" nullable:"true"`
	ListName *string `json:"list_name" nullable:"true"`
}

// BringLoginIn is schemas.BringLoginIn. Its email is stripped, then 3 to 200 characters; the password 1 to 200.
type BringLoginIn struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// BringListOut is schemas.BringListOut.
type BringListOut struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// BringListsOut is schemas.BringListsOut.
type BringListsOut struct {
	Lists []BringListOut `json:"lists"`
}

// BringListIn is schemas.BringListIn.
type BringListIn struct {
	UUID string `json:"uuid"`
}

// ShoppingStartIn is schemas.ShoppingStartIn.
type ShoppingStartIn struct {
	WeekStart string `json:"week_start" format:"date" pattern:"^(000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-[0-9]{2}-[0-9]{2}$"`
	Replace   bool   `json:"replace,omitempty" default:"false"`
}

// ShoppingTickIn is schemas.ShoppingTickIn.
type ShoppingTickIn struct {
	Ticked bool `json:"ticked"`
}

// ShoppingChoiceIn is schemas.ShoppingChoiceIn: buy false drops the line, true keeps it (also a staple), null goes back to
// the default.
type ShoppingChoiceIn struct {
	Key string `json:"key" minLength:"1" maxLength:"200"`
	Buy *bool  `json:"buy" nullable:"true"`
}

// ShoppingNameIn is what the family calls a line from now on; null goes back to the name the rules gave.
type ShoppingNameIn struct {
	Key  string  `json:"key" minLength:"1" maxLength:"200"`
	Name *string `json:"name" nullable:"true"`
}

// ShoppingArticlesOut are the names Bring! knows: an item of such a name gets its icon and aisle.
type ShoppingArticlesOut struct {
	Names []string `json:"names"`
}

// ShoppingExtraIn is schemas.ShoppingExtraIn: both stripped, the name 1 to 100 characters, the amount at most 50.
type ShoppingExtraIn struct {
	Name   string `json:"name"`
	Amount string `json:"amount,omitempty" default:""`
}

// ShoppingSendIn is schemas.ShoppingSendIn: the version the sender saw, and the amount text of each line.
type ShoppingSendIn struct {
	Version string            `json:"version"`
	Specs   map[string]string `json:"specs"`
}

// ShoppingMealOut is schemas.ShoppingMealOut.
type ShoppingMealOut struct {
	EntryID int64    `json:"entry_id"`
	Date    string   `json:"date" format:"date"`
	Slot    string   `json:"slot" enum:"breakfast,snack,lunch,dinner"`
	Title   string   `json:"title"`
	People  *float64 `json:"people" nullable:"true"`
	Ticked  bool     `json:"ticked"`
}

// ShoppingNoteOut is schemas.ShoppingNoteOut.
type ShoppingNoteOut struct {
	Date string `json:"date" format:"date"`
	Slot string `json:"slot" enum:"breakfast,snack,lunch,dinner"`
	Note string `json:"note"`
}

// ShoppingAmountOut is schemas.ShoppingAmountOut.
type ShoppingAmountOut struct {
	Amount float64 `json:"amount"`
	Unit   *string `json:"unit" nullable:"true"`
}

// ShoppingLineOut is schemas.ShoppingLineOut.
type ShoppingLineOut struct {
	Key     string              `json:"key"`
	Name    string              `json:"name"`
	Amounts []ShoppingAmountOut `json:"amounts"`
	Extras  []string            `json:"extras"`
	Meals   []string            `json:"meals"`
	Staple  bool                `json:"staple"`
	// Describing words of the recipes ("mehligkochende"), part of the amount text Bring! gets
	Details []string `json:"details"`
	Buy     bool     `json:"buy"`
	// The names a parent's correction replaced with this one; empty: none
	RenamedFrom []string `json:"renamed_from"`
	origins     []shopping.Origin
}

// ShoppingExtraOut is schemas.ShoppingExtraOut.
type ShoppingExtraOut struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Amount string `json:"amount"`
}

// ShoppingOut is schemas.ShoppingOut.
type ShoppingOut struct {
	WeekStart string             `json:"week_start" format:"date"`
	WeekEnd   string             `json:"week_end" format:"date"`
	StartedBy *string            `json:"started_by" nullable:"true"`
	ChangedBy *string            `json:"changed_by" nullable:"true"`
	ChangedAt string             `json:"changed_at" format:"date-time"`
	Meals     []ShoppingMealOut  `json:"meals"`
	Notes     []ShoppingNoteOut  `json:"notes"`
	Lines     []ShoppingLineOut  `json:"lines"`
	Extras    []ShoppingExtraOut `json:"extras"`
	Version   string             `json:"version"`
}

// ShoppingStateOut is schemas.ShoppingStateOut.
type ShoppingStateOut struct {
	List *ShoppingOut `json:"list"`
}

// ShoppingSentOut is schemas.ShoppingSentOut: kept says the list changed while it was being sent, so it stays, to check and
// send what's missing.
type ShoppingSentOut struct {
	Sent int64 `json:"sent"`
	Kept bool  `json:"kept"`
}

// renewBefore is how long before Bring! says a session ends it is renewed, so it doesn't end halfway through a send.
const renewBefore = 300

// loginCodes are what Bring! refuses a login with: the parent has to log in again in the settings (answered with 400, the
// rest with 502).
var loginCodes = map[string]bool{bring.LoginFailed: true, bring.LoginExpired: true}

// bringError is _bring_call's failure: a Bring! failure becomes the error the frontend shows; anything else stays.
func bringError(err error) error {
	if f, ok := bring.AsFailed(err); ok {
		status := http.StatusBadGateway
		if loginCodes[f.Code] {
			status = http.StatusBadRequest
		}
		return apierr.New(status, f.Code, nil)
	}
	return err
}

func notSetUp() error { return apierr.New(http.StatusBadRequest, "bring_not_set_up", nil) }

func bringOut(l q.BringLogin, found bool) BringOut {
	if !found {
		return BringOut{}
	}
	out := BringOut{Email: &l.Email}
	if l.ListUuid.Valid {
		out.ListUUID = &l.ListUuid.String
	}
	if l.ListName.Valid {
		out.ListName = &l.ListName.String
	}
	return out
}

func loginOf(ctx context.Context, tx *q.Queries) (q.BringLogin, bool, error) {
	l, err := tx.BringLogin(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return q.BringLogin{}, false, nil
	}
	return l, err == nil, err
}

func keptSession(l q.BringLogin) bring.Session {
	return bring.Session{
		UUID: l.Uuid.String, PublicUUID: l.PublicUuid.String, Token: l.AccessToken.String,
		RefreshToken: l.RefreshToken.String, ExpiresAt: l.ExpiresAt.Float64,
	}
}

func seconds(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// currentSession is _current_session: the session to use, as stored now: a password from before becomes one, an ended
// one is renewed, and one Bring! refused (refused: its token) is renewed unless another request renewed it meanwhile. One
// renewal at a time: two requests renewing at once (or a new login meanwhile) mustn't overwrite each other, and with a
// refresh token Bring! may only accept once, the second renewal would fail although the first worked. Bring! is called
// with no transaction open; the new session is stored in one of its own.
func (s *server) currentSession(ctx context.Context, refused *string) (bring.Session, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	login, found, err := loginOf(ctx, q.New(s.DB))
	if err != nil {
		return bring.Session{}, err
	}
	if !found {
		return bring.Session{}, notSetUp()
	}
	var renewed bring.Session
	switch {
	case login.Password.String != "":
		renewed, err = s.Bring.Login(ctx, login.Email, login.Password.String)
	case login.ExpiresAt.Float64-renewBefore <= seconds(time.Now()) || refused != nil && login.AccessToken.Valid && login.AccessToken.String == *refused:
		renewed, err = s.Bring.Refresh(ctx, keptSession(login))
	default:
		return keptSession(login), nil
	}
	if err != nil {
		return bring.Session{}, err
	}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		return tx.RenewBringSession(ctx, q.RenewBringSessionParams{
			Uuid: sql.NullString{String: renewed.UUID, Valid: true}, PublicUuid: sql.NullString{String: renewed.PublicUUID, Valid: true},
			AccessToken:  sql.NullString{String: renewed.Token, Valid: true},
			RefreshToken: sql.NullString{String: renewed.RefreshToken, Valid: true},
			ExpiresAt:    sql.NullFloat64{Float64: renewed.ExpiresAt, Valid: true},
		})
	})
	return renewed, err
}

// withSession is _with_session: runs a Bring! call with the kept session; one Bring! ended early (401) is renewed once and
// the call tried again. The error may be a bring.Failed.
func (s *server) withSession(ctx context.Context, call func(bring.Session) error) error {
	session, err := s.currentSession(ctx, nil)
	if err != nil {
		return err
	}
	err = call(session)
	if f, ok := bring.AsFailed(err); !ok || f.Status != http.StatusUnauthorized {
		return err
	}
	session, err = s.currentSession(ctx, &session.Token)
	if err != nil {
		return err
	}
	return call(session)
}

// lists is _lists: the lists of the account, with a Bring! failure as the error the frontend shows.
func (s *server) lists(ctx context.Context) ([]bring.List, error) {
	var lists []bring.List
	err := s.withSession(ctx, func(session bring.Session) (err error) {
		lists, err = s.Bring.Lists(ctx, session)
		return err
	})
	return lists, bringError(err)
}

func listsOut(lists []bring.List) BringListsOut {
	out := BringListsOut{Lists: make([]BringListOut, len(lists))}
	for i, l := range lists {
		out.Lists[i] = BringListOut{UUID: l.UUID, Name: l.Name}
	}
	return out
}

// validate is what pydantic's BringLoginIn does beyond the schema: the email stripped, both counted.
func (in BringLoginIn) validate() (email string, err error) {
	var bad invalid
	email = pytext.Strip(in.Email)
	bad.length(email, 3, 200, "email")
	bad.length(in.Password, 1, 200, "password")
	return email, bad.err()
}

// validate is what pydantic's BringListIn does beyond the schema.
func (in BringListIn) validate() error {
	var bad invalid
	bad.length(in.UUID, 1, 64, "uuid")
	return bad.err()
}

// validate is what pydantic's ShoppingExtraIn does beyond the schema.
func (in ShoppingExtraIn) validate() (name, amount string, err error) {
	var bad invalid
	name, amount = pytext.Strip(in.Name), pytext.Strip(in.Amount)
	bad.length(name, 1, 100, "name")
	bad.length(amount, 0, 50, "amount")
	return name, amount, bad.err()
}

// validate is the new name, stripped and as Bring! writes it if it knows it; empty: back to the rules' name.
func (in ShoppingNameIn) validate() (string, error) {
	if in.Name == nil {
		return "", nil
	}
	var bad invalid
	name := strings.Join(pytext.Split(*in.Name), " ")
	bad.length(name, 1, 100, "name")
	return bring.ArticleName(name), bad.err()
}

// validate is what pydantic's ShoppingSendIn does beyond the schema.
func (in ShoppingSendIn) validate() error {
	var bad invalid
	bad.length(in.Version, 0, 100, "version")
	for key, spec := range in.Specs {
		if pytext.Len(key) > 200 {
			bad.add("string_too_long", "String should have at most 200 characters", "specs", key, "[key]")
		}
		bad.length(spec, 0, 200, "specs", key)
	}
	return bad.err()
}

// openList is _open: the open list, if there is one.
func openList(ctx context.Context, tx *q.Queries) (q.ShoppingList, bool, error) {
	list, err := tx.OpenShoppingList(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return q.ShoppingList{}, false, nil
	}
	return list, err == nil, err
}

func openOrError(ctx context.Context, tx *q.Queries) (q.ShoppingList, error) {
	list, found, err := openList(ctx, tx)
	if err == nil && !found {
		err = apierr.NotFound("shopping_none")
	}
	return list, err
}

func nameOf(ctx context.Context, tx *q.Queries, id sql.NullInt64) (*string, error) {
	if !id.Valid {
		return nil, nil
	}
	user, err := tx.UserByID(ctx, id.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user.Name, nil
}

// correctedNames are the parents' corrections of the names (see shopping.Combine).
func correctedNames(ctx context.Context, tx *q.Queries) (map[string]string, error) {
	rows, err := tx.ShoppingNames(ctx)
	names := map[string]string{}
	for _, row := range rows {
		names[row.Key] = row.Name
	}
	return names, err
}

// keepName keeps a correction for every name the rules gave in the line of this key (to empty: takes them back), and
// with it what was chosen for the line; where it joins another line, that one's choice counts.
func (s *server) keepName(ctx context.Context, tx *q.Queries, list q.ShoppingList, lineKey, to string) error {
	out, err := s.shoppingOut(ctx, tx, list)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(out.Lines, func(l ShoppingLineOut) bool { return l.Key == lineKey })
	if at < 0 {
		return apierr.New(http.StatusConflict, "shopping_changed", nil)
	}
	line := out.Lines[at]
	for _, origin := range line.origins {
		if to == "" || to == origin.Name {
			err = tx.ForgetShoppingName(ctx, origin.Key)
		} else {
			err = tx.KeepShoppingName(ctx, q.KeepShoppingNameParams{Key: origin.Key, Name: to})
		}
		if err != nil {
			return err
		}
	}
	after, err := s.shoppingOut(ctx, tx, list)
	if err != nil {
		return err
	}
	for _, l := range after.Lines {
		known := slices.ContainsFunc(out.Lines, func(was ShoppingLineOut) bool { return was.Key == l.Key })
		if !known && l.Buy != line.Buy {
			if err := shopping.Choose(ctx, tx, list.ID, l.Key, line.Buy); err != nil {
				return err
			}
		}
	}
	return nil
}

// shoppingOut is _out: the list as the plan and the parents' decisions work it out now.
func (s *server) shoppingOut(ctx context.Context, tx *q.Queries, list q.ShoppingList) (ShoppingOut, error) {
	set, err := settings.Get(ctx, tx)
	if err != nil {
		return ShoppingOut{}, err
	}
	entries, err := plan.Week(ctx, tx, list.WeekStart.Time)
	if err != nil {
		return ShoppingOut{}, err
	}
	found, err := plan.Recipes(ctx, tx, entries)
	if err != nil {
		return ShoppingOut{}, err
	}
	tickedRows, err := tx.ShoppingMealsOf(ctx, list.ID)
	if err != nil {
		return ShoppingOut{}, err
	}
	ticked := map[int64]bool{}
	for _, m := range tickedRows {
		ticked[m.EntryID] = true
	}
	var sources []shopping.Source
	out := ShoppingOut{Meals: []ShoppingMealOut{}, Notes: []ShoppingNoteOut{}}
	for _, e := range entries {
		if !e.RecipeID.Valid {
			if e.Note.Valid && e.Note.String != "" {
				out.Notes = append(out.Notes, ShoppingNoteOut{Date: dayText(e.Date.Time), Slot: e.Slot, Note: e.Note.String})
			}
			continue
		}
		recipe := found[e.RecipeID.Int64]
		meal := ShoppingMealOut{EntryID: e.ID, Date: dayText(e.Date.Time), Slot: e.Slot, Title: recipe.Title, Ticked: ticked[e.ID]}
		if e.People.Valid {
			meal.People = &e.People.Float64
		}
		out.Meals = append(out.Meals, meal)
		if !ticked[e.ID] {
			continue
		}
		people := float64(set.FamilySize)
		if e.People.Valid && e.People.Float64 != 0 {
			people = e.People.Float64
		}
		factor := scaling.Factor(recipe.Servings, recipe.ServingsUnit.Valid, people, set.FamilySize)
		ingredients, err := tx.IngredientsOfRecipe(ctx, recipe.ID)
		if err != nil {
			return ShoppingOut{}, err
		}
		for _, ing := range ingredients {
			var amount *float64
			if ing.Amount.Valid {
				amount = &ing.Amount.Float64
			}
			sources = append(sources, shopping.Source{
				Name: ing.Name, Amount: scaling.Scale(amount, ing.Unit.String, factor), Unit: ing.Unit.String, Meal: recipe.Title,
			})
		}
	}
	choiceRows, err := tx.ShoppingChoicesOf(ctx, list.ID)
	if err != nil {
		return ShoppingOut{}, err
	}
	choices := map[string]bool{}
	for _, c := range choiceRows {
		choices[c.Key] = c.Buy
	}
	extraRows, err := tx.ShoppingExtrasOf(ctx, list.ID)
	if err != nil {
		return ShoppingOut{}, err
	}
	out.Extras = []ShoppingExtraOut{}
	var extras []shopping.Extra
	for _, e := range extraRows {
		out.Extras = append(out.Extras, ShoppingExtraOut{ID: e.ID, Name: e.Name, Amount: e.Amount})
		extras = append(extras, shopping.Extra{Name: e.Name, Amount: e.Amount})
	}
	names, err := correctedNames(ctx, tx)
	if err != nil {
		return ShoppingOut{}, err
	}
	lines := shopping.Combine(sources, extras, set.Staples, names)
	buys := make([]bool, len(lines))
	out.Lines = []ShoppingLineOut{}
	for i, l := range lines {
		buy, chosen := choices[l.Key]
		if !chosen {
			buy = !l.Staple
		}
		buys[i] = buy
		item := ShoppingLineOut{
			Key: l.Key, Name: l.Name, Amounts: []ShoppingAmountOut{}, Extras: nonNil(l.Extras), Meals: nonNil(l.Meals),
			Staple: l.Staple, Details: nonNil(l.Details), Buy: buy,
			RenamedFrom: []string{}, origins: l.Origins,
		}
		for _, origin := range l.Origins {
			if origin.Corrected {
				item.RenamedFrom = append(item.RenamedFrom, origin.Name)
			}
		}
		for _, a := range l.Amounts {
			amount := ShoppingAmountOut{Amount: a.Amount}
			if a.Unit != "" {
				unit := a.Unit
				amount.Unit = &unit
			}
			item.Amounts = append(item.Amounts, amount)
		}
		out.Lines = append(out.Lines, item)
	}
	// What would be sent: a meal planned meanwhile (unticked) or a note changes nothing in it
	if out.Version, err = shopping.Version(lines, buys); err != nil {
		return ShoppingOut{}, err
	}
	out.WeekStart, out.WeekEnd = dayText(list.WeekStart.Time), dayText(list.WeekStart.AddDate(0, 0, 6))
	if out.StartedBy, err = nameOf(ctx, tx, list.CreatedBy); err != nil {
		return ShoppingOut{}, err
	}
	if out.ChangedBy, err = nameOf(ctx, tx, list.UpdatedBy); err != nil {
		return ShoppingOut{}, err
	}
	out.ChangedAt = isoformat(list.UpdatedAt.Time)
	return out, nil
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// answerList is the open list as it is now, read once a change is committed.
func (s *server) answerList(ctx context.Context) (*struct{ Body ShoppingOut }, error) {
	tx := q.New(s.DB)
	list, err := openOrError(ctx, tx)
	if err != nil {
		return nil, err
	}
	out, err := s.shoppingOut(ctx, tx, list)
	return &struct{ Body ShoppingOut }{out}, err
}

// change is _changed: runs a change to the open list and stamps who made it and when, in one transaction; the list is
// answered as it is after.
func (s *server) change(ctx context.Context, apply func(tx *q.Queries, list q.ShoppingList) error) (*struct{ Body ShoppingOut }, error) {
	me := auth.FromContext(ctx).ID
	// A write finishes when the client hangs up
	ctx = context.WithoutCancel(ctx)
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		list, err := openOrError(ctx, tx)
		if err != nil {
			return err
		}
		if err := apply(tx, list); err != nil {
			return err
		}
		return tx.TouchShoppingList(ctx, q.TouchShoppingListParams{
			UpdatedBy: sql.NullInt64{Int64: me, Valid: true}, UpdatedAt: stored.Time{Time: s.Now()}, ID: list.ID,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.answerList(ctx)
}

// isSingletonConflict says whether err is the unique index on shopping_lists.singleton refusing a second list; any other
// failure is not that.
func isSingletonConflict(err error) bool {
	var failure sqlite3.Error
	return errors.As(err, &failure) && failure.ExtendedCode == sqlite3.ErrConstraintUnique &&
		strings.Contains(err.Error(), "shopping_lists.singleton")
}

var errSingleton = errors.New("shopping: another list was started at the same moment")

func (s *server) registerShopping() {
	tags := []string{"shopping"}

	parentOnly(s, huma.Operation{
		OperationID: "read_bring", Method: http.MethodGet, Path: "/api/bring", Tags: tags, Summary: "Read Bring",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body BringOut }, error) {
		login, found, err := loginOf(ctx, q.New(s.DB))
		return &struct{ Body BringOut }{bringOut(login, found)}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "bring_login", Method: http.MethodPost, Path: "/api/bring/login", Tags: tags, Summary: "Bring Login",
		Description: "Checks the login with Bring! before storing it; a new login forgets the chosen list.",
	}, func(ctx context.Context, in *struct{ Body BringLoginIn }) (*struct{ Body BringListsOut }, error) {
		email, err := in.Body.validate()
		if err != nil {
			return nil, err
		}
		ctx = context.WithoutCancel(ctx)
		session, err := s.Bring.Login(ctx, email, in.Body.Password)
		if err != nil {
			return nil, bringError(err)
		}
		lists, err := s.Bring.Lists(ctx, session)
		if err != nil {
			return nil, bringError(err)
		}
		// Bring!'s session, never the password
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			return tx.KeepBringLogin(ctx, q.KeepBringLoginParams{
				Email: email, Uuid: sql.NullString{String: session.UUID, Valid: true},
				PublicUuid:   sql.NullString{String: session.PublicUUID, Valid: true},
				AccessToken:  sql.NullString{String: session.Token, Valid: true},
				RefreshToken: sql.NullString{String: session.RefreshToken, Valid: true},
				ExpiresAt:    sql.NullFloat64{Float64: session.ExpiresAt, Valid: true},
			})
		})
		return &struct{ Body BringListsOut }{listsOut(lists)}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "bring_lists", Method: http.MethodGet, Path: "/api/bring/lists", Tags: tags, Summary: "Bring Lists",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body BringListsOut }, error) {
		if _, found, err := loginOf(ctx, q.New(s.DB)); err != nil || !found {
			if err == nil {
				err = notSetUp()
			}
			return nil, err
		}
		// Asking Bring! may renew the session: that finishes when the client hangs up
		lists, err := s.lists(context.WithoutCancel(ctx))
		return &struct{ Body BringListsOut }{listsOut(lists)}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "choose_bring_list", Method: http.MethodPut, Path: "/api/bring/list", Tags: tags, Summary: "Choose Bring List",
	}, func(ctx context.Context, in *struct{ Body BringListIn }) (*struct{ Body BringOut }, error) {
		if err := in.Body.validate(); err != nil {
			return nil, err
		}
		ctx = context.WithoutCancel(ctx)
		if _, found, err := loginOf(ctx, q.New(s.DB)); err != nil || !found {
			if err == nil {
				err = notSetUp()
			}
			return nil, err
		}
		lists, err := s.lists(ctx)
		if err != nil {
			return nil, err
		}
		name := ""
		known := false
		for _, l := range lists {
			if l.UUID == in.Body.UUID {
				name, known = l.Name, true
			}
		}
		if !known {
			return nil, apierr.New(http.StatusBadRequest, "bring_unknown_list", nil)
		}
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			if _, found, err := loginOf(ctx, tx); err != nil || !found {
				if err == nil {
					err = notSetUp()
				}
				return err
			}
			return tx.ChooseBringList(ctx, q.ChooseBringListParams{
				ListUuid: sql.NullString{String: in.Body.UUID, Valid: true}, ListName: sql.NullString{String: name, Valid: true},
			})
		})
		if err != nil {
			return nil, err
		}
		login, found, err := loginOf(ctx, q.New(s.DB))
		return &struct{ Body BringOut }{bringOut(login, found)}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "bring_logout", Method: http.MethodDelete, Path: "/api/bring", Tags: tags, Summary: "Bring Logout",
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		ctx = context.WithoutCancel(ctx)
		return &struct{}{}, db.InTx(ctx, s.DB, func(tx *q.Queries) error { return tx.DeleteBringLogin(ctx) })
	})

	parentOnly(s, huma.Operation{
		OperationID: "read_shopping", Method: http.MethodGet, Path: "/api/shopping", Tags: tags, Summary: "Read Shopping",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body ShoppingStateOut }, error) {
		tx := q.New(s.DB)
		list, found, err := openList(ctx, tx)
		if err != nil || !found {
			return &struct{ Body ShoppingStateOut }{}, err
		}
		out, err := s.shoppingOut(ctx, tx, list)
		return &struct{ Body ShoppingStateOut }{ShoppingStateOut{&out}}, err
	})

	parentOnly(s, huma.Operation{
		OperationID: "start_shopping", Method: http.MethodPost, Path: "/api/shopping", Tags: tags, Summary: "Start Shopping",
		Description: "Starts the list for a week with every planned recipe ticked; the open one if it is for that week.",
	}, func(ctx context.Context, in *struct{ Body ShoppingStartIn }) (*struct{ Body ShoppingOut }, error) {
		me := auth.FromContext(ctx).ID
		day := parseDay(in.Body.WeekStart)
		ctx = context.WithoutCancel(ctx)
		otherWeek := apierr.New(http.StatusConflict, "shopping_other_week", nil)
		err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			set, err := settings.Get(ctx, tx)
			if err != nil {
				return err
			}
			if !weeks.StartOf(day, int(set.WeekStart)).Equal(day) {
				return apierr.New(http.StatusBadRequest, "shopping_bad_week", nil)
			}
			open, found, err := openList(ctx, tx)
			if err != nil {
				return err
			}
			if s.AfterOpenList != nil {
				open, found = s.AfterOpenList(open, found)
			}
			if found && open.WeekStart.Equal(day) {
				return nil
			}
			if found {
				if !in.Body.Replace {
					return otherWeek
				}
				if err := tx.DeleteShoppingList(ctx, open.ID); err != nil {
					return err
				}
			}
			entries, err := plan.Week(ctx, tx, day)
			if err != nil {
				return err
			}
			id, err := tx.InsertShoppingList(ctx, q.InsertShoppingListParams{
				WeekStart: stored.Date{Time: day}, CreatedBy: sql.NullInt64{Int64: me, Valid: true}, CreatedAt: stored.Time{Time: s.Now()},
				UpdatedBy: sql.NullInt64{Int64: me, Valid: true}, UpdatedAt: stored.Time{Time: s.Now()},
			})
			if isSingletonConflict(err) {
				// The other parent started one at the same moment (one list at most: `singleton` is unique); any other
				// failure is not that. Everything done here is undone.
				return errSingleton
			}
			if err != nil {
				return err
			}
			for _, e := range entries {
				if e.RecipeID.Valid {
					if err := tx.InsertShoppingMeal(ctx, q.InsertShoppingMealParams{ListID: id, EntryID: e.ID}); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if errors.Is(err, errSingleton) {
			list, found, err := openList(ctx, q.New(s.DB))
			if err != nil {
				return nil, err
			}
			if !found || !list.WeekStart.Equal(day) {
				return nil, otherWeek
			}
		} else if err != nil {
			return nil, err
		}
		return s.answerList(ctx)
	})

	parentOnly(s, huma.Operation{
		OperationID: "discard_shopping", Method: http.MethodDelete, Path: "/api/shopping", Tags: tags, Summary: "Discard Shopping",
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		ctx = context.WithoutCancel(ctx)
		return &struct{}{}, db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			list, found, err := openList(ctx, tx)
			if err != nil || !found {
				return err
			}
			return tx.DeleteShoppingList(ctx, list.ID)
		})
	})

	parentOnly(s, huma.Operation{
		OperationID: "tick_meal", Method: http.MethodPut, Path: "/api/shopping/meals/{entry_id}", Tags: tags, Summary: "Tick Meal",
	}, func(ctx context.Context, in *struct {
		EntryID int64 `path:"entry_id"`
		Body    ShoppingTickIn
	}) (*struct{ Body ShoppingOut }, error) {
		return s.change(ctx, func(tx *q.Queries, list q.ShoppingList) error {
			entries, err := plan.Week(ctx, tx, list.WeekStart.Time)
			if err != nil {
				return err
			}
			planned := false
			for _, e := range entries {
				planned = planned || e.ID == in.EntryID && e.RecipeID.Valid
			}
			if !planned {
				return apierr.New(http.StatusBadRequest, "shopping_not_in_week", nil)
			}
			return shopping.Tick(ctx, tx, list.ID, in.EntryID, in.Body.Ticked)
		})
	})

	parentOnly(s, huma.Operation{
		OperationID: "choose_line", Method: http.MethodPut, Path: "/api/shopping/lines", Tags: tags, Summary: "Choose Line",
		Description: "buy: False drops the line, True keeps it (also a staple), None goes back to the default.",
	}, func(ctx context.Context, in *struct{ Body ShoppingChoiceIn }) (*struct{ Body ShoppingOut }, error) {
		return s.change(ctx, func(tx *q.Queries, list q.ShoppingList) error {
			if in.Body.Buy == nil {
				return tx.DeleteShoppingChoice(ctx, q.DeleteShoppingChoiceParams{ListID: list.ID, Key: in.Body.Key})
			}
			return shopping.Choose(ctx, tx, list.ID, in.Body.Key, *in.Body.Buy)
		})
	})

	parentOnly(s, huma.Operation{
		OperationID: "rename_line", Method: http.MethodPut, Path: "/api/shopping/names", Tags: tags, Summary: "Rename Line",
		Description: "What the family calls a line, on this list and every later one; null goes back to the recipes' name.",
	}, func(ctx context.Context, in *struct{ Body ShoppingNameIn }) (*struct{ Body ShoppingOut }, error) {
		name, err := in.Body.validate()
		if err != nil {
			return nil, err
		}
		return s.change(ctx, func(tx *q.Queries, list q.ShoppingList) error {
			return s.keepName(context.WithoutCancel(ctx), tx, list, in.Body.Key, name)
		})
	})

	parentOnly(s, huma.Operation{
		OperationID: "read_shopping_articles", Method: http.MethodGet, Path: "/api/shopping/articles", Tags: tags,
		Summary: "Read Shopping Articles",
	}, func(context.Context, *struct{}) (*struct{ Body ShoppingArticlesOut }, error) {
		return &struct{ Body ShoppingArticlesOut }{ShoppingArticlesOut{Names: bring.ArticleNames()}}, nil
	})

	parentOnly(s, huma.Operation{
		OperationID: "add_extra", Method: http.MethodPost, Path: "/api/shopping/extras", Tags: tags, Summary: "Add Extra",
	}, func(ctx context.Context, in *struct{ Body ShoppingExtraIn }) (*struct{ Body ShoppingOut }, error) {
		name, amount, err := in.Body.validate()
		if err != nil {
			return nil, err
		}
		return s.change(ctx, func(tx *q.Queries, list q.ShoppingList) error {
			position, err := tx.NextExtraPosition(ctx, list.ID)
			if err != nil {
				return err
			}
			err = tx.InsertShoppingExtra(ctx, q.InsertShoppingExtraParams{ListID: list.ID, Name: name, Amount: amount, Position: position})
			if err != nil {
				return err
			}
			names, err := correctedNames(ctx, tx)
			if err != nil {
				return err
			}
			// Asked for by name: bought, even if the line of that name was dropped or is usually at home
			return shopping.Choose(ctx, tx, list.ID, shopping.CorrectedKey(name, names), true)
		})
	})

	parentOnly(s, huma.Operation{
		OperationID: "remove_extra", Method: http.MethodDelete, Path: "/api/shopping/extras/{extra_id}", Tags: tags,
		Summary: "Remove Extra",
	}, func(ctx context.Context, in *struct {
		ExtraID int64 `path:"extra_id"`
	}) (*struct{ Body ShoppingOut }, error) {
		return s.change(ctx, func(tx *q.Queries, list q.ShoppingList) error {
			return tx.DeleteShoppingExtra(ctx, q.DeleteShoppingExtraParams{ID: in.ExtraID, ListID: list.ID})
		})
	})

	parentOnly(s, huma.Operation{
		OperationID: "send_shopping", Method: http.MethodPost, Path: "/api/shopping/send", Tags: tags, Summary: "Send Shopping",
		Description: "Sends the lines to buy, with the amount texts the sender saw, and deletes the list once Bring! has them.",
	}, func(ctx context.Context, in *struct{ Body ShoppingSendIn }) (*struct{ Body ShoppingSentOut }, error) {
		if err := in.Body.validate(); err != nil {
			return nil, err
		}
		// Once Bring! has the items the list is dealt with, whether or not the client waits
		ctx = context.WithoutCancel(ctx)
		tx := q.New(s.DB)
		list, err := openOrError(ctx, tx)
		if err != nil {
			return nil, err
		}
		login, found, err := loginOf(ctx, tx)
		if err != nil {
			return nil, err
		}
		if !found || login.ListUuid.String == "" {
			return nil, notSetUp()
		}
		current, err := s.shoppingOut(ctx, tx, list)
		if err != nil {
			return nil, err
		}
		if current.Version != in.Body.Version {
			return nil, apierr.New(http.StatusConflict, "shopping_changed", nil)
		}
		// Under Bring!'s article id, so it gets its icon and aisle (issue #70)
		var items []bring.Item
		for _, line := range current.Lines {
			if line.Buy {
				items = append(items, bring.Item{Name: bring.ArticleID(line.Name), Spec: in.Body.Specs[line.Key]})
			}
		}
		if len(items) == 0 {
			return nil, apierr.New(http.StatusBadRequest, "shopping_empty", nil)
		}
		// No transaction is open while Bring! is asked
		err = s.withSession(ctx, func(session bring.Session) error {
			return s.Bring.Add(ctx, session, login.ListUuid.String, items)
		})
		if err != nil {
			return nil, bringError(err)
		}
		sent := &struct{ Body ShoppingSentOut }{ShoppingSentOut{Sent: int64(len(items))}}
		// Someone changed the list while Bring! was called: keep it, so that change isn't thrown away unseen
		err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			list, found, err := openList(ctx, tx)
			if err != nil || !found {
				return err
			}
			now, err := s.shoppingOut(ctx, tx, list)
			if err != nil {
				return err
			}
			if now.Version != in.Body.Version {
				sent.Body.Kept = true
				return nil
			}
			return tx.DeleteShoppingList(ctx, list.ID)
		})
		return sent, err
	})
}
