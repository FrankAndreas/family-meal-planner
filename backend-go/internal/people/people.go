// Package people keeps the planner's people in step with the family hub (hub_people.py).
//
// Everyone the hub lets use the planner gets a row here, linked by hub_id; name, role, language, theme and the confirmed
// mail address (if the hub shares it) follow the hub. A row the hub no longer lists is hidden (is_active 0) with its
// stars and favourites, and loses its address, until the person comes back or a parent deletes the data here. Rows from
// before the hub are linked by name the first time.
//
// The refresh state (when the last refresh finished, whether one is running) lives in a People value owned by the app
// (auth.Auth.People), not in package variables: each test gets its own.
package people

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

const (
	RefreshSeconds = 60
	// BackoffSeconds: after the hub failed to answer, the next try waits this long (requests go on with the people
	// kept here).
	BackoffSeconds = 10
)

// People refreshes the people from the hub: at most every RefreshSeconds unless forced, one refresh at a time.
type People struct {
	DB  *sql.DB
	Hub *hub.Client
	// Now is the app's clock (api.Deps.Now), for the rows' created_at (nil: time.Now).
	Now func() time.Time
	// IntervalNow is the clock of the refresh interval (nil: time.Now, which reads the monotonic clock).
	IntervalNow func() time.Time

	// mu guards the fields below. Who waits for a running refresh waits for its done channel, so a waiter can stop
	// after a timeout.
	mu      sync.Mutex
	last    time.Time // when the last refresh finished; zero: not yet
	running *refresh  // nil: none
}

// New is the people of the app's database, refreshed through client.
func New(conn *sql.DB, client *hub.Client) *People {
	return &People{DB: conn, Hub: client}
}

func read(clock func() time.Time) time.Time {
	if clock != nil {
		return clock()
	}
	return time.Now()
}

// Forget makes the next chance refresh (tests, and the fake hub's changes).
func (p *People) Forget() {
	p.mu.Lock()
	p.last = time.Time{}
	p.mu.Unlock()
}

// refresh is one run of a refresh; done is closed when it has ended.
type refresh struct{ done chan struct{} }

// claim starts a refresh, unless one is running or (not forced) the last is younger than RefreshSeconds (nil: it
// doesn't start). The caller holds p.mu and then calls run.
func (p *People) claim(force bool) *refresh {
	if p.running != nil || (!force && !p.last.IsZero() && read(p.IntervalNow).Sub(p.last) < RefreshSeconds*time.Second) {
		return nil
	}
	p.running = &refresh{done: make(chan struct{})}
	return p.running
}

// Refresh takes the planner's people from the hub, at most every RefreshSeconds unless forced. Asked with the login of
// the person using the app; when the hub answers no one (that person has no access), nothing changes. One refresh at a
// time: other requests meanwhile go on with the people kept here instead of waiting for a slow hub. Returns whether it
// went to the hub (false: skipped).
func (p *People) Refresh(ctx context.Context, login hub.Login, force bool) (bool, error) {
	p.mu.Lock()
	mine := p.claim(force)
	p.mu.Unlock()
	if mine == nil {
		return false, nil
	}
	// The request that started it may hang up meanwhile: the refresh still ends (a half-aborted one helps no one)
	err := p.fetchAndApply(context.WithoutCancel(ctx), login, mine)
	return true, err
}

func (p *People) fetchAndApply(ctx context.Context, login hub.Login, mine *refresh) error {
	defer func() {
		p.mu.Lock()
		p.running = nil
		close(mine.done)
		p.mu.Unlock()
	}()
	// The hub is asked outside any transaction
	people, err := p.Hub.FetchPeople(login)
	if err != nil {
		if errors.Is(err, hub.ErrUnavailable) {
			p.mu.Lock()
			p.last = read(p.IntervalNow).Add(-(RefreshSeconds - BackoffSeconds) * time.Second)
			p.mu.Unlock()
		}
		return err
	}
	if len(people) == 0 {
		return nil
	}
	err = p.apply(ctx, people)
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrConstraint {
		// Another process got there first: start from what it wrote
		err = p.apply(ctx, people)
	}
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.last = read(p.IntervalNow)
	p.mu.Unlock()
	return nil
}

// WaitForRunning waits until a running refresh has finished, at most d and not longer than ctx. Only for a person the
// app doesn't know yet: their first requests often come together, and the one that didn't refresh would answer "no
// access" a moment before the other one adds them. Everyone else goes on without waiting (one refresh at a time).
func (p *People) WaitForRunning(ctx context.Context, d time.Duration) {
	p.mu.Lock()
	running := p.running
	p.mu.Unlock()
	if running == nil {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-running.done:
	case <-ctx.Done():
	case <-timer.C:
	}
}

// nameKey is the name trimmed and case-folded: names are unique regardless of case.
func nameKey(name string) string { return pytext.Casefold(pytext.Strip(name)) }

func language(l string) sql.NullString {
	if l == "de" || l == "en" {
		return sql.NullString{String: l, Valid: true}
	}
	return sql.NullString{}
}

// email is what the hub's client makes of a shared address: stripped and case-folded, none for none (the Python
// client's `str(data["email"]).strip().casefold() if data.get("email") else None`).
func email(p hub.Person) sql.NullString {
	if !p.EmailShared || p.Email == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: nameKey(p.Email), Valid: true}
}

func (p *People) apply(ctx context.Context, people []hub.Person) error {
	for _, person := range people {
		if person.Role != "PARENT" && person.Role != "CHILD" {
			return fmt.Errorf("people: the hub sent the unknown role %q", person.Role)
		}
	}
	now := stored.Time{Time: read(p.Now)}
	return db.InTx(ctx, p.DB, func(tx *q.Queries) error {
		rows, err := tx.AllUsers(ctx)
		if err != nil {
			return err
		}
		byHub := map[int64]q.User{}
		for _, row := range rows {
			if row.HubID.Valid {
				byHub[row.HubID.Int64] = row
			}
		}
		// Rows from before the hub are linked by name at the switch only (while no row has a hub id yet), and only to a
		// hub person of the same role: later, a new person with an old name would take over that row and its stars
		unlinked := map[string]q.User{}
		if len(byHub) == 0 {
			for _, row := range rows {
				unlinked[row.NameKey] = row
			}
		}
		matched := map[int]q.User{} // by the person's hub id
		listed := map[int64]bool{}  // row ids
		hubName := map[int64]string{}
		for _, person := range people {
			row, ok := byHub[int64(person.ID)]
			if !ok {
				key := nameKey(person.Name)
				if candidate, found := unlinked[key]; found && candidate.Role == person.Role {
					row, ok = candidate, true
					delete(unlinked, key)
				}
			}
			if ok {
				matched[person.ID] = row
				listed[row.ID] = true
				hubName[row.ID] = person.Name
			}
		}

		// Names are unique here too: before renaming, every row in the way steps aside (names may be swapped in the
		// hub, or a hidden person's name taken by someone new, who then keeps it)
		wanted := map[string]bool{}
		for _, person := range people {
			wanted[nameKey(person.Name)] = true
		}
		setName := func(id int64, name string) error {
			return tx.SetUserName(ctx, q.SetUserNameParams{Name: name, NameKey: nameKey(name), ID: id})
		}
		for _, row := range rows {
			switch {
			case listed[row.ID] && row.Name != hubName[row.ID]:
				err = setName(row.ID, fmt.Sprintf("~%d", row.ID))
			case !listed[row.ID] && wanted[row.NameKey]:
				err = setName(row.ID, fmt.Sprintf("%s (%d)", row.Name, row.ID))
			}
			if err != nil {
				return err
			}
		}

		for _, person := range people {
			if row, ok := matched[person.ID]; ok {
				err = tx.UpdateUserFromHub(ctx, q.UpdateUserFromHubParams{
					HubID: sql.NullInt64{Int64: int64(person.ID), Valid: true},
					Name:  person.Name, NameKey: nameKey(person.Name), Role: person.Role,
					Language: language(person.Language), Theme: sql.NullString{String: person.Theme, Valid: true},
					Email: email(person), ID: row.ID,
				})
				if err != nil {
					return err
				}
			}
		}
		for _, person := range people {
			if _, ok := matched[person.ID]; !ok {
				err = tx.InsertUser(ctx, q.InsertUserParams{
					HubID: sql.NullInt64{Int64: int64(person.ID), Valid: true},
					Name:  person.Name, NameKey: nameKey(person.Name), Role: person.Role,
					Language: language(person.Language), Theme: sql.NullString{String: person.Theme, Valid: true},
					Email: email(person), CreatedAt: now,
				})
				if err != nil {
					return err
				}
			}
		}
		for _, row := range rows {
			if !listed[row.ID] {
				if err := tx.HideUser(ctx, row.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

const roleParent = "PARENT"

// User is the person behind a request: their users row.
type User struct{ q.User }

// IsParent says whether the person is a parent.
func (u User) IsParent() bool { return u.Role == roleParent }

// MaySee is User.may_see: what belongs to someone (an inbox item, a mail address): parents see everything, a child
// only their own.
func (u User) MaySee(owner sql.NullInt64) bool {
	return u.IsParent() || (owner.Valid && owner.Int64 == u.ID)
}
