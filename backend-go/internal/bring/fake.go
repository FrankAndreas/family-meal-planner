package bring

import (
	"context"
	"sync"
	"time"
)

// Sent is one send to a list.
type Sent struct {
	List  string
	Items []Item
}

// Fake is FakeBring, for tests and browser tests (BRING_FAKE=1): the password "wrong" is refused, an item named "FAIL"
// fails the send, the refresh token "revoked" isn't renewed and the token "Bearer stale" is refused as Bring! ending a
// session early.
type Fake struct {
	mu sync.Mutex
	// sent and refreshed: what the fake was asked
	sent      []Sent
	refreshed []string
	// BeforeAdd and AfterAdd are for tests: called around an add (an error from BeforeAdd is the add's)
	BeforeAdd func(session Session, listUUID string, items []Item) error
	AfterAdd  func(session Session, listUUID string, items []Item)
}

// NewFake is a fake that has been asked nothing.
func NewFake() *Fake { return &Fake{} }

// Sent are the sends so far (FakeBring.sent).
func (f *Fake) Sent() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Sent(nil), f.sent...)
}

// Refreshed are the tokens the fake was asked to renew.
func (f *Fake) Refreshed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.refreshed...)
}

func inAnHour() float64 { return unixSeconds(time.Now().Add(time.Hour)) }

func (f *Fake) Login(_ context.Context, _, password string) (Session, error) {
	if password == "wrong" {
		return Session{}, &Failed{Code: LoginFailed, Reason: LoginFailed}
	}
	return Session{
		UUID: "fake-user", PublicUUID: "fake-public", Token: "Bearer fake", RefreshToken: "fake-refresh", ExpiresAt: inAnHour(),
	}, nil
}

func (f *Fake) Refresh(_ context.Context, session Session) (Session, error) {
	f.mu.Lock()
	f.refreshed = append(f.refreshed, session.Token)
	f.mu.Unlock()
	if session.RefreshToken == "revoked" {
		return Session{}, &Failed{Code: LoginExpired, Reason: LoginExpired}
	}
	return Session{
		UUID: session.UUID, PublicUUID: session.PublicUUID, Token: "Bearer fake-renewed", RefreshToken: session.RefreshToken,
		ExpiresAt: inAnHour(),
	}, nil
}

func check(session Session) error {
	if session.Token == "Bearer stale" {
		return &Failed{Code: Other, Reason: "HTTP 401", Status: 401}
	}
	return nil
}

func (f *Fake) Lists(_ context.Context, session Session) ([]List, error) {
	if err := check(session); err != nil {
		return nil, err
	}
	return []List{{"fake-home", "Zuhause"}, {"fake-office", "Büro"}}, nil
}

func (f *Fake) Add(_ context.Context, session Session, listUUID string, items []Item) error {
	if f.BeforeAdd != nil {
		if err := f.BeforeAdd(session, listUUID, items); err != nil {
			return err
		}
	}
	if err := check(session); err != nil {
		return err
	}
	for _, item := range items {
		if item.Name == "FAIL" {
			return &Failed{Code: Other, Reason: Other}
		}
	}
	f.mu.Lock()
	f.sent = append(f.sent, Sent{listUUID, append([]Item(nil), items...)})
	f.mu.Unlock()
	if f.AfterAdd != nil {
		f.AfterAdd(session, listUUID, items)
	}
	return nil
}
