// Package bring is Bring! (spec 2026-11-06): the planner logs in with a family member's own account and adds items to
// one of its lists. Bring! has no official API for this; the calls are the ones the Bring! apps make, as used by the
// bring-api library behind Home Assistant's integration (github.com/miaucl/bring-api). If Bring! changes them,
// sending fails with "bring_failed" and the list in the planner stays (bring.py).
package bring

import (
	"context"
	"errors"
)

// Codes of a Failed.
const (
	// LoginFailed: email or password refused.
	LoginFailed = "bring_login_failed"
	// LoginExpired: Bring! won't renew the session, e.g. the password was changed there: log in again.
	LoginExpired = "bring_login_expired"
	// ListGone: the chosen list isn't there any more.
	ListGone = "bring_list_gone"
	// Other: anything else.
	Other = "bring_failed"
)

// Failed is BringFailed: what went wrong with Bring!, as a code (see above). Status is the HTTP status Bring! answered
// with, 0 for none.
type Failed struct {
	Code   string
	Reason string
	Status int
}

func (f *Failed) Error() string {
	if f.Reason != "" {
		return f.Reason
	}
	return f.Code
}

// AsFailed is the Failed in err, if there is one.
func AsFailed(err error) (*Failed, bool) {
	var f *Failed
	ok := errors.As(err, &f)
	return f, ok
}

// Session is a Bring! login: what the planner keeps instead of the password. Token is the Authorization header's value;
// RefreshToken renews it once it ends (ExpiresAt, Unix seconds).
type Session struct {
	UUID         string
	PublicUUID   string
	Token        string
	RefreshToken string
	ExpiresAt    float64
}

// Item is what is sent to a list: Bring!'s article id (or a name of our own) and the text shown under it.
type Item struct {
	Name string
	Spec string
}

// List is one of the account's lists.
type List struct {
	UUID string
	Name string
}

// Client is BringClient: Bring! as the planner uses it. HTTP is the real one, Fake the one of tests and browser tests.
type Client interface {
	Login(ctx context.Context, email, password string) (Session, error)
	Refresh(ctx context.Context, session Session) (Session, error)
	Lists(ctx context.Context, session Session) ([]List, error)
	Add(ctx context.Context, session Session, listUUID string, items []Item) error
}

// NewClient is client(): the fake with BRING_FAKE=1 (fake), else the real service.
func NewClient(fake bool) Client {
	if fake {
		return NewFake()
	}
	return &HTTP{}
}
