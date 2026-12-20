// Package fetch loads a recipe page named in a mail or pasted by someone: only public web servers, never the home
// network (fetch.py). The address is checked after resolving the name, inside the dialler, for the link and for every
// redirect, and the connection goes to exactly an address that was just checked (no second lookup an attacker could
// answer differently); the socket checks the address it connects to once more. No proxy from the environment can stand
// between the check and the server.
package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
)

const (
	// MaxBytes is the largest page or picture.
	MaxBytes     = 3 * 1024 * 1024
	MaxRedirects = 5
	// Step is how long one step (a link, or one redirect) may take.
	Step = 10 * time.Second
	// Total: the whole fetch (redirects and reading included) ends by then at the latest, also when the caller sets no
	// deadline: a server trickling a byte every few seconds can't hold a request or an import.
	Total = 30 * time.Second
	// UserAgent is what the servers are told.
	UserAgent = "Mozilla/5.0 (Menüplaner; family use)"
)

// PageTypes are what a page may be.
var PageTypes = []string{"text/html", "application/ld+json", "application/xhtml+xml"}

// ErrRefused is the address is not a public web server (FetchRefused).
var ErrRefused = errors.New("fetch refused")

// ErrFailed is the page couldn't be loaded, or isn't what was asked for (FetchFailed).
var ErrFailed = errors.New("fetch failed")

// Error is ErrRefused or ErrFailed with Python's reason: the address for a refusal; "dns", "deadline", "connection",
// "http 404", "too big", "type" or "redirects" for a failure.
type Error struct {
	Kind   error
	Reason string
}

func (e *Error) Error() string { return e.Kind.Error() + ": " + e.Reason }

// Unwrap lets errors.Is find ErrRefused and ErrFailed.
func (e *Error) Unwrap() error { return e.Kind }

func refused(address string) error { return &Error{ErrRefused, address} }
func failed(reason string) error   { return &Error{ErrFailed, reason} }

// Refused is a refusal of this address, for callers that check addresses of their own (FetchRefused).
func Refused(address string) error { return refused(address) }

// Failed is a failure with this reason (FetchFailed).
func Failed(reason string) error { return failed(reason) }

// Page is what a link gave.
type Page struct {
	URL string
	// ContentType is the header, in lower case
	ContentType string
	Body        []byte
}

// Text is the body as text, in the page's charset (UTF-8 if it names none or one that isn't known); what can't be read
// becomes U+FFFD.
func (p Page) Text() string {
	charset := "utf-8"
	if _, after, found := strings.Cut(p.ContentType, "charset="); found {
		before, _, _ := strings.Cut(after, ";")
		if c := strings.TrimSpace(before); c != "" {
			charset = c
		}
	}
	switch strings.ToLower(charset) {
	case "iso-8859-1", "iso8859-1", "latin-1", "latin1", "l1", "iso_8859-1", "8859", "cp819", "iso-ir-100":
		// Python's codec is the real Latin-1 (not windows-1252, which is what the web's label stands for)
		if text, err := charmap.ISO8859_1.NewDecoder().Bytes(p.Body); err == nil {
			return string(text)
		}
	}
	if e, err := htmlindex.Get(charset); err == nil {
		if text, err := e.NewDecoder().Bytes(p.Body); err == nil {
			return string(text)
		}
	}
	return strings.ToValidUTF8(string(p.Body), "\ufffd")
}

// Resolver is the list of addresses of a host name.
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// Fetcher fetches links. The zero value is the real one; the fields are what tests replace.
type Fetcher struct {
	// Resolve looks a name up (nil: the system's resolver)
	Resolve Resolver
	// Dial connects to an address that was checked, as "ip:port" (nil: a plain TCP connection whose socket checks the
	// address once more)
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// TLS is the client's TLS configuration (nil: the system's roots)
	TLS *tls.Config
	// MaxBytes is the size limit, StepTimeout and TotalTimeout the time limits (0: MaxBytes, Step, Total)
	MaxBytes     int64
	StepTimeout  time.Duration
	TotalTimeout time.Duration
}

// Options say what a fetch accepts.
type Options struct {
	// Accept lists the content types (prefixes) taken (nil: PageTypes)
	Accept []string
	// AllowedHosts: HTTPS to one of these hosts only, for the first address and every redirect (nil: any public host)
	AllowedHosts []string
}

// Page fetches a page.
func (f *Fetcher) Page(ctx context.Context, link string) (Page, error) {
	return f.Get(ctx, link, Options{})
}

// Get is fetch(): the page at link. Its errors are *Error (ErrRefused, ErrFailed), or the context's own error when the
// caller gave up.
func (f *Fetcher) Get(ctx context.Context, link string, o Options) (Page, error) {
	accept := o.Accept
	if accept == nil {
		accept = PageTypes
	}
	total := f.TotalTimeout
	if total == 0 {
		total = Total
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()
	transport := &http.Transport{
		// No proxy from the environment: the connection must go to the checked address
		Proxy:       nil,
		DialContext: f.dialer(ctx),
		// Every hop connects, and so is checked, afresh
		DisableKeepAlives: true,
		// The body is asked for unpacked: a small packed body could unpack to far more than the limit
		DisableCompression: true,
		TLSClientConfig:    f.TLS,
	}
	// The dials still pending are cancelled when the fetch is over
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for range MaxRedirects + 1 {
		if o.AllowedHosts != nil {
			if err := allowed(link, o.AllowedHosts); err != nil {
				return Page{}, err
			}
		}
		if ctx.Err() != nil {
			return Page{}, f.ended(parent, ctx)
		}
		u, err := check(link)
		if err != nil {
			return Page{}, err
		}
		page, next, err := f.hop(ctx, client, u, link, accept)
		if err != nil {
			return Page{}, f.ended(parent, ctx, err)
		}
		if next == "" {
			return page, nil
		}
		joined, ok := Join(link, next)
		if !ok {
			return Page{}, refused(next)
		}
		link = joined
	}
	return Page{}, failed("redirects")
}

// ended is the error of a fetch that was cut short or went wrong: a refusal or failure as it is, the caller's own
// error when they gave up, else "deadline" once the time is up and "connection" for any other trouble.
func (f *Fetcher) ended(parent, ctx context.Context, causes ...error) error {
	var e *Error
	for _, err := range causes {
		if errors.As(err, &e) && ctx.Err() == nil {
			return err
		}
	}
	if err := parent.Err(); errors.Is(err, context.Canceled) {
		return err
	}
	if ctx.Err() != nil {
		return failed("deadline")
	}
	return failed("connection")
}

// hop is one request: a redirect's address, or the page.
func (f *Fetcher) hop(ctx context.Context, client *http.Client, u *url.URL, link string, accept []string) (page Page, next string, err error) {
	step := f.StepTimeout
	if step == 0 {
		step = Step
	}
	ctx, cancel := context.WithTimeout(ctx, step)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Page{}, "", refused(link)
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "text/html,*/*;q=0.5")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return Page{}, "", err
	}
	defer resp.Body.Close()
	max := f.MaxBytes
	if max == 0 {
		max = MaxBytes
	}
	// Read only as far as the limit: one byte more is enough to know
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return Page{}, "", err
	}
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
		if location := resp.Header.Get("Location"); location != "" {
			return Page{}, location, nil
		}
	}
	if resp.StatusCode != http.StatusOK {
		return Page{}, "", failed("http " + strconv.Itoa(resp.StatusCode))
	}
	if int64(len(body)) > max {
		return Page{}, "", failed("too big")
	}
	kind := strings.ToLower(resp.Header.Get("Content-Type"))
	for _, a := range accept {
		if strings.HasPrefix(kind, a) {
			if body == nil {
				body = []byte{}
			}
			return Page{URL: link, ContentType: kind, Body: body}, "", nil
		}
	}
	return Page{}, "", failed("type")
}

// Join is urljoin: the address ref names, seen from base.
func Join(base, ref string) (string, bool) {
	b, err := url.Parse(base)
	if err != nil {
		return "", false
	}
	r, err := url.Parse(ref)
	if err != nil {
		return "", false
	}
	return b.ResolveReference(r).String(), true
}

// allowed: with an allowlist, HTTPS to one of these hosts only.
func allowed(link string, hosts []string) error {
	u, err := url.Parse(link)
	if err != nil || strings.ToLower(u.Scheme) != "https" {
		return refused(link)
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range hosts {
		if h == host {
			return nil
		}
	}
	return refused(link)
}

// check is _checked without the lookup: the link, if it may be fetched at all: http or https, a host, port 80 or 443
// (none, or 0, is the scheme's own). A malformed address (bad port, broken brackets, empty labels) is refused like an
// unsafe one. The link's credentials are dropped (never sent) and a non-ASCII host becomes its ASCII form.
func check(link string) (*url.URL, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, refused(link)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := u.Hostname()
	if (u.Scheme != "http" && u.Scheme != "https") || host == "" {
		return nil, refused(link)
	}
	port := u.Port()
	if port == "0" {
		port = ""
	}
	if port != "" && port != "80" && port != "443" {
		return nil, refused(link)
	}
	u.User = nil
	u.Fragment = ""
	if _, err := netip.ParseAddr(host); err != nil {
		ascii, ok := asciiName(host)
		if !ok {
			return nil, refused(link)
		}
		host = ascii
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	u.Host = host
	if port != "" {
		u.Host = host + ":" + port
	}
	return u, nil
}

// asciiName is the host name as it is looked up, if it can be one: no empty label (but one dot at the end) and none
// over 63 characters, as Python's encoding of a name demands before any lookup.
func asciiName(host string) (string, bool) {
	name := host
	for i := 0; i < len(name); i++ {
		if name[i] >= 0x80 {
			var err error
			if name, err = idna.Lookup.ToASCII(name); err != nil {
				return "", false
			}
			break
		}
	}
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if label == "" || len(label) > 63 {
			return "", false
		}
	}
	return name, true
}

// dialer is dialContext, ended with the fetch: Go's Transport dials on a context that has neither the request's deadline
// nor its cancellation, so this puts the fetch's own on it (a dial still pending when the fetch is over is cancelled).
func (f *Fetcher) dialer(fetch context.Context) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(fetch, cancel)()
		if deadline, ok := fetch.Deadline(); ok {
			var stop context.CancelFunc
			ctx, stop = context.WithDeadline(ctx, deadline)
			defer stop()
		}
		return f.dialContext(ctx, network, address)
	}
}

// dialContext is the one place a connection is made: the host is resolved here, once, every address must be public,
// and the connection goes to one of those addresses, never to a name.
func (f *Fetcher) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, refused(address)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, refused(address)
	}
	var addresses []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{a}
	} else if addresses, err = f.lookup(ctx, host); err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, failed("dns")
	}
	for _, a := range addresses {
		if !IsPublic(a) {
			return nil, refused(host)
		}
	}
	var last error
	for _, a := range addresses {
		target := netip.AddrPortFrom(a.WithZone(""), uint16(port)).String()
		var conn net.Conn
		if f.Dial != nil {
			conn, err = f.Dial(ctx, "tcp", target)
		} else {
			step := f.StepTimeout
			if step == 0 {
				step = Step
			}
			dialer := &net.Dialer{Control: control, Timeout: step}
			conn, err = dialer.DialContext(ctx, "tcp", target)
		}
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var e *Error
		if errors.As(err, &e) {
			return nil, err
		}
		last = err
	}
	return nil, fmt.Errorf("%w: %v", failed("connection"), last)
}

// control is checked by the socket itself, with the address it is about to connect to.
func control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !IsPublic(ap.Addr()) {
		return refused(address)
	}
	return nil
}

// lookup is the host's addresses, given up when ctx is done: a resolver need not honour it.
func (f *Fetcher) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	resolve := f.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	type found struct {
		addresses []netip.Addr
		err       error
	}
	answer := make(chan found, 1)
	go func() {
		addresses, err := resolve(ctx, host)
		answer <- found{addresses, err}
	}()
	select {
	case r := <-answer:
		if r.err != nil {
			return nil, failed("dns")
		}
		return r.addresses, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
