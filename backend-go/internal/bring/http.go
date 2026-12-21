package bring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	apiURL = "https://api.getbring.com/rest/"
	// APIKey is the key every Bring! client sends (bring-api's const.py); it identifies the app, not the account.
	APIKey = "cof4Nc6D8saplXjE3h3HXqHH8m7VU2i1Gs0g85Sp"
	// Timeout of one call
	Timeout = 20 * time.Second
	// maxAnswer is what is read of an answer at most; Bring!'s are a few kilobytes.
	maxAnswer = 4 << 20
)

// HTTP is the real Bring!. The zero value works; Client and Log are for tests.
type HTTP struct {
	Client *http.Client
	Log    *slog.Logger
	// Now is the clock of a session's end (nil: the real one)
	Now func() time.Time
}

func (h *HTTP) client() *http.Client {
	if h.Client != nil {
		return h.Client
	}
	// A redirect is not followed: it would send the password or the refresh token again, maybe to another host (Python's
	// urllib doesn't resend a body on a 307 or 308)
	return &http.Client{Timeout: Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// reason is what an error says without the URL a *url.Error carries (it holds the user's and the list's uuid).
func reason(err error) string {
	for {
		var u *url.Error
		if !errors.As(err, &u) {
			return err.Error()
		}
		err = u.Err
	}
}

func (h *HTTP) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

func (h *HTTP) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func unixSeconds(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// call is _call. form and body are a form or a JSON body (at most one); session is nil for the login.
func (h *HTTP) call(ctx context.Context, method, path string, session *Session, form [][2]string, body any) ([]byte, error) {
	var data io.Reader
	contentType := ""
	switch {
	case form != nil:
		var parts []string
		for _, kv := range form {
			parts = append(parts, url.QueryEscape(kv[0])+"="+url.QueryEscape(kv[1]))
		}
		data = strings.NewReader(strings.Join(parts, "&"))
		contentType = "application/x-www-form-urlencoded"
	case body != nil:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return nil, &Failed{Code: Other, Reason: err.Error()}
		}
		data = bytes.NewReader(bytes.TrimRight(buf.Bytes(), "\n"))
		contentType = "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, apiURL+path, data)
	if err != nil {
		return nil, &Failed{Code: Other, Reason: err.Error()}
	}
	req.Header.Set("X-BRING-API-KEY", APIKey)
	req.Header.Set("X-BRING-CLIENT", "android")
	req.Header.Set("X-BRING-APPLICATION", "bring")
	req.Header.Set("X-BRING-COUNTRY", "CH")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if session != nil {
		req.Header.Set("Authorization", session.Token)
		req.Header.Set("X-BRING-USER-UUID", session.UUID)
		req.Header.Set("X-BRING-PUBLIC-USER-UUID", session.PublicUUID)
	}
	resp, err := h.client().Do(req)
	if err != nil {
		// The text of a transport error names the URL, never the form
		h.log().Warn("Bring! unreachable", "error", reason(err))
		return nil, &Failed{Code: Other, Reason: reason(err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		if session == nil && (resp.StatusCode == 400 || resp.StatusCode == 401) {
			return nil, &Failed{Code: LoginFailed, Reason: "HTTP " + strconv.Itoa(resp.StatusCode)}
		}
		first, _, _ := strings.Cut(path, "/")
		h.log().Warn("Bring! call failed", "method", method, "path", first, "status", resp.StatusCode)
		return nil, &Failed{Code: Other, Reason: "HTTP " + strconv.Itoa(resp.StatusCode), Status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		h.log().Warn("Bring! unreachable", "error", reason(err))
		return nil, &Failed{Code: Other, Reason: reason(err)}
	}
	return raw, nil
}

// object is _json: the answer as a JSON object (numbers as json.Number, so Python's int and float stay apart).
func object(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, &Failed{Code: Other, Reason: "unreadable answer"}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, &Failed{Code: Other, Reason: "unreadable answer"}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, &Failed{Code: Other, Reason: "unreadable answer"}
	}
	return m, nil
}

// text is Python's str() of a JSON value, as the answers' fields are read.
func text(v any) string {
	switch v := v.(type) {
	case nil:
		return "None"
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			f, _ := strconv.ParseFloat(string(v), 64)
			return strconv.FormatFloat(f, 'g', -1, 64)
		}
		return string(v)
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

// or is data.get(key, def): the value, or def when the key is missing (a null is a value: "None").
func get(data map[string]any, key, def string) string {
	v, ok := data[key]
	if !ok {
		return def
	}
	return text(v)
}

// seconds is _seconds: expires_in of an answer; without one the token counts as ended, so it is renewed before the
// next use.
func seconds(v any) float64 {
	var f float64
	switch v := v.(type) {
	case json.Number:
		f, _ = strconv.ParseFloat(string(v), 64)
	case string:
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(v), 64); err != nil {
			return 0
		}
	case bool:
		if v {
			f = 1
		}
	default:
		return 0
	}
	if math.IsNaN(f) || f < 0 {
		return 0
	}
	return f
}

// Login is login: with the account's email and password.
func (h *HTTP) Login(ctx context.Context, email, password string) (Session, error) {
	raw, err := h.call(ctx, http.MethodPost, "v2/bringauth", nil, [][2]string{{"email", email}, {"password", password}}, nil)
	if err != nil {
		return Session{}, err
	}
	data, err := object(raw)
	if err != nil {
		return Session{}, err
	}
	uuid, hasUUID := data["uuid"]
	access, hasAccess := data["access_token"]
	if !hasUUID || !hasAccess {
		return Session{}, &Failed{Code: Other, Reason: "unreadable login answer"}
	}
	return Session{
		UUID:         text(uuid),
		PublicUUID:   get(data, "publicUuid", ""),
		Token:        get(data, "token_type", "Bearer") + " " + text(access),
		RefreshToken: get(data, "refresh_token", ""),
		ExpiresAt:    unixSeconds(h.now()) + seconds(data["expires_in"]),
	}, nil
}

// Refresh is a new token for the session, as the Bring! apps renew theirs (bring-api's retrieve_new_access_token).
func (h *HTTP) Refresh(ctx context.Context, session Session) (Session, error) {
	form := [][2]string{{"grant_type", "refresh_token"}, {"refresh_token", session.RefreshToken}}
	// With the session's headers, as bring-api sends it
	raw, err := h.call(ctx, http.MethodPost, "v2/bringauth/token", &session, form, nil)
	if err != nil {
		// Refused: the refresh token ended or was revoked (e.g. the password changed in Bring!)
		if f, ok := AsFailed(err); ok && (f.Status == 400 || f.Status == 401) {
			return Session{}, &Failed{Code: LoginExpired, Reason: f.Error(), Status: f.Status}
		}
		return Session{}, err
	}
	data, err := object(raw)
	if err != nil {
		return Session{}, err
	}
	access, ok := data["access_token"]
	if !ok {
		return Session{}, &Failed{Code: Other, Reason: "unreadable token answer"}
	}
	refresh := session.RefreshToken
	if v := data["refresh_token"]; truthy(v) {
		refresh = text(v)
	}
	return Session{
		UUID:         session.UUID,
		PublicUUID:   session.PublicUUID,
		Token:        get(data, "token_type", "Bearer") + " " + text(access),
		RefreshToken: refresh,
		ExpiresAt:    unixSeconds(h.now()) + seconds(data["expires_in"]),
	}, nil
}

// truthy is Python's bool() of a decoded JSON value.
func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, _ := strconv.ParseFloat(string(v), 64)
		return f != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// Lists are the account's lists.
func (h *HTTP) Lists(ctx context.Context, session Session) ([]List, error) {
	raw, err := h.call(ctx, http.MethodGet, "bringusers/"+session.UUID+"/lists", &session, nil, nil)
	if err != nil {
		return nil, err
	}
	data, err := object(raw)
	if err != nil {
		return nil, err
	}
	unreadable := &Failed{Code: Other, Reason: "unreadable lists"}
	items, ok := data["lists"].([]any)
	if !ok {
		return nil, unreadable
	}
	lists := []List{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, unreadable
		}
		id, hasID := m["listUuid"]
		name, hasName := m["name"]
		if !hasID || !hasName {
			return nil, unreadable
		}
		lists = append(lists, List{UUID: text(id), Name: text(name)})
	}
	return lists, nil
}

// Add puts the items on the list.
func (h *HTTP) Add(ctx context.Context, session Session, listUUID string, items []Item) error {
	type change struct {
		Accuracy  string `json:"accuracy"`
		Altitude  string `json:"altitude"`
		Latitude  string `json:"latitude"`
		Longitude string `json:"longitude"`
		ItemID    string `json:"itemId"`
		Spec      string `json:"spec"`
		Operation string `json:"operation"`
	}
	// No item uuid: Bring! then updates the item of that name if the list has it (as bring-api's save_item and
	// update_item do), so sending again never adds an item twice
	changes := make([]change, len(items))
	for i, item := range items {
		changes[i] = change{"0.0", "0.0", "0.0", "0.0", item.Name, item.Spec, "TO_PURCHASE"}
	}
	body := struct {
		Changes []change `json:"changes"`
		Sender  string   `json:"sender"`
	}{changes, ""}
	_, err := h.call(ctx, http.MethodPut, "v2/bringlists/"+listUUID+"/items", &session, nil, body)
	if f, ok := AsFailed(err); ok && (f.Status == 403 || f.Status == 404) {
		// The chosen list was deleted, or the account lost access to it
		return &Failed{Code: ListGone, Reason: f.Error(), Status: f.Status}
	}
	return err
}
