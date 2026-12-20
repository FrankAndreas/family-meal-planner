package fetch_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
)

var html = map[string]string{"Content-Type": "text/html; charset=utf-8"}

func page(body string) fetchtest.Response {
	return fetchtest.Response{Header: html, Body: []byte(body)}
}

func redirect(location string) fetchtest.Response {
	return fetchtest.Response{Status: 302, Header: map[string]string{"Location": location}}
}

func refused(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, fetch.ErrRefused) {
		t.Fatalf("not refused: %v", err)
	}
}

func failed(t *testing.T, err error, reason string) {
	t.Helper()
	var e *fetch.Error
	if !errors.Is(err, fetch.ErrFailed) || !errors.As(err, &e) || reason != "" && e.Reason != reason {
		t.Fatalf("want a failure %q: %v", reason, err)
	}
}

func TestRefused(t *testing.T) {
	for _, link := range []string{
		"http://127.0.0.1/",
		"http://10.0.0.5/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]/",
		"http://[fd00::1]/",
		// IPv6 forms of an IPv4 address inside: NAT64 (well-known and local prefix) and the old IPv4-compatible form
		"http://[64:ff9b::7f00:1]/",
		"http://[64:ff9b::c0a8:10a]/",
		"http://[64:ff9b:1::a00:5]/",
		"http://[::127.0.0.1]/",
		// SIIT's IPv4-translated form, and the old site-local range
		"http://[::ffff:0:c0a8:10a]/",
		"http://[fec0::1]/",
		"http://nat64.example/",
		"http://inside.example/",
		"http://nas.local/",
		"http://public.example:8080/",
		"ftp://public.example/",
		"file:///etc/passwd",
	} {
		t.Run(link, func(t *testing.T) {
			world := fetchtest.New()
			_, err := world.Fetcher().Page(context.Background(), link)
			refused(t, err)
			if got := world.Opened(); len(got) != 0 {
				t.Fatalf("opened %v", got)
			}
		})
	}
}

func TestPublicPage(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/r?x=1", page("<p>Rösti</p>"))
	got, err := world.Fetcher().Page(context.Background(), "https://public.example/r?x=1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text() != "<p>Rösti</p>" || got.URL != "https://public.example/r?x=1" {
		t.Fatalf("%q %q", got.Text(), got.URL)
	}
	// Through TLS to the checked address, the name kept for the certificate
	if o := world.Opened(); len(o) != 1 || o[0].Host != "public.example" || o[0].IP != fetchtest.Public || !o[0].TLS {
		t.Fatalf("opened %+v", o)
	}
}

func TestRedirectIntoHomeNetworkRefused(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/r", redirect("http://127.0.0.1/admin"))
	_, err := world.Fetcher().Page(context.Background(), "https://public.example/r")
	refused(t, err)
	if len(world.Opened()) != 1 {
		t.Fatalf("opened %v", world.Links())
	}
}

// Review Focus 4: refused at every hop.
func TestRedirectIntoHomeNetwork(t *testing.T) {
	for _, target := range []string{
		"http://192.168.1.2/", "http://[fd00::1]/", "http://[64:ff9b::c0a8:102]/", "http://[::ffff:192.168.1.2]/",
		"http://[fec0::1]/", "//nas.local/", "https://public.example@192.168.1.2/",
	} {
		world := fetchtest.New()
		world.Add("public.example", "/r", redirect(target))
		_, err := world.Fetcher().Page(context.Background(), "https://public.example/r")
		refused(t, err)
		if len(world.Opened()) != 1 {
			t.Fatalf("%s: opened %v", target, world.Links())
		}
	}
	// A name that resolves into the home network, after a good first hop, at any later hop too
	for name, address := range map[string]string{
		"v6-local.example": "fd00::1", "nat64-home.example": "64:ff9b::c0a8:0102", "mapped.example": "::ffff:192.168.1.2",
		"site.example": "fec0::1", "home.example": "192.168.1.2", "loopback.example": "127.0.0.1",
	} {
		world := fetchtest.New()
		world.Name(name, address)
		world.Add("public.example", "/a", redirect("/b"))
		world.Add("public.example", "/b", redirect("http://"+name+"/c"))
		_, err := world.Fetcher().Page(context.Background(), "http://public.example/a")
		refused(t, err)
		if len(world.Opened()) != 2 {
			t.Fatalf("%s: opened %v", name, world.Links())
		}
		// and straight away
		_, err = fetchtest.New().Fetcher().Page(context.Background(), "http://"+name+"/")
		failed(t, err, "dns")
	}
}

// A second DNS answer can't lead anywhere else: the name is looked up once and the connection goes to the address
// that was checked, and a name with any home address is refused as a whole.
func TestDialsTheCheckedAddress(t *testing.T) {
	world := fetchtest.New()
	world.Add("rebind.example", "/", page("ok"))
	f := world.Fetcher()
	var asked int
	f.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		asked++
		if asked == 1 {
			return []netip.Addr{netip.MustParseAddr(fetchtest.Public)}, nil
		}
		return []netip.Addr{netip.MustParseAddr("192.168.1.2")}, nil
	}
	if _, err := f.Page(context.Background(), "http://rebind.example/"); err != nil {
		t.Fatal(err)
	}
	if o := world.Opened(); asked != 1 || len(o) != 1 || o[0].IP != fetchtest.Public {
		t.Fatalf("asked %d times, opened %+v", asked, o)
	}
	f.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(fetchtest.Public), netip.MustParseAddr("10.0.0.1")}, nil
	}
	_, err := f.Page(context.Background(), "http://rebind.example/")
	refused(t, err)
	if len(world.Opened()) != 1 {
		t.Fatalf("opened %v", world.Links())
	}
}

// The real dialler's socket checks the address it connects to once more, whatever the check before it said.
func TestTheSocketChecksTheAddress(t *testing.T) {
	f := &fetch.Fetcher{
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(fetchtest.Public)}, nil
		},
	}
	for _, address := range []string{"192.168.1.5:80", "127.0.0.1:80", "[::1]:443", "[::ffff:10.0.0.1]:80", "not an address"} {
		err := fetch.Control("tcp", address, nil)
		refused(t, err)
	}
	if err := fetch.Control("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("a public address: %v", err)
	}
	// With the real dialler (no Dial), a loopback server is refused whatever the resolver says
	f.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	_, err := f.Page(context.Background(), "http://loopback.example/")
	refused(t, err)
}

func TestRedirectFollowed(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/a", fetchtest.Response{Status: 301, Header: map[string]string{"Location": "/b"}})
	world.Add("public.example", "/b", page("ok"))
	got, err := world.Fetcher().Page(context.Background(), "https://public.example/a")
	if err != nil || got.URL != "https://public.example/b" {
		t.Fatalf("%v %v", got.URL, err)
	}
}

func TestTooManyRedirects(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/loop", redirect("/loop"))
	_, err := world.Fetcher().Page(context.Background(), "https://public.example/loop")
	failed(t, err, "redirects")
	if n := len(world.Opened()); n != fetch.MaxRedirects+1 {
		t.Fatalf("%d hops", n)
	}
}

func TestTooBig(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/big", page(strings.Repeat("x", 11)))
	f := world.Fetcher()
	f.MaxBytes = 10
	_, err := f.Page(context.Background(), "https://public.example/big")
	failed(t, err, "too big")
	world.Add("public.example", "/ok", page(strings.Repeat("x", 10)))
	if _, err := f.Page(context.Background(), "https://public.example/ok"); err != nil {
		t.Fatal(err)
	}
}

func TestWrongType(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/f.zip", fetchtest.Response{Header: map[string]string{"Content-Type": "application/zip"}, Body: []byte("PK")})
	_, err := world.Fetcher().Page(context.Background(), "https://public.example/f.zip")
	failed(t, err, "type")
}

func TestImageWhenAsked(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/a.jpg", fetchtest.Response{Header: map[string]string{"Content-Type": "image/jpeg"}, Body: []byte("\xff\xd8")})
	got, err := world.Fetcher().Get(context.Background(), "https://public.example/a.jpg", fetch.Options{Accept: []string{"image/"}})
	if err != nil || string(got.Body) != "\xff\xd8" {
		t.Fatalf("%q %v", got.Body, err)
	}
}

func TestHTTPError(t *testing.T) {
	_, err := fetchtest.New().Fetcher().Page(context.Background(), "https://public.example/missing")
	failed(t, err, "http 404")
}

func TestMalformedURLsRefused(t *testing.T) {
	for _, link := range []string{"http://a..b/", "http://x.ch:abc/", "http://[::1/", "http://[x", "http://" + strings.Repeat("a", 64) + ".example/"} {
		_, err := fetchtest.New().Fetcher().Page(context.Background(), link)
		refused(t, err)
	}
}

func TestAllowlistRefusesOtherHostsAndRedirects(t *testing.T) {
	world := fetchtest.New()
	world.Name("www.swissmilk.ch", "93.184.216.40")
	world.Name("evil.example", "93.184.216.41")
	allowed := fetch.Options{AllowedHosts: []string{"www.swissmilk.ch"}}
	world.Add("www.swissmilk.ch", "/a/", redirect("https://evil.example/x"))
	f := world.Fetcher()
	_, err := f.Get(context.Background(), "https://www.swissmilk.ch/a/", allowed)
	refused(t, err)
	if o := world.Opened(); len(o) != 1 || o[0].Host != "www.swissmilk.ch" {
		t.Fatalf("opened %+v", o)
	}
	_, err = f.Get(context.Background(), "http://www.swissmilk.ch/a/", allowed)
	refused(t, err)
	_, err = f.Get(context.Background(), "https://evil.example/x", allowed)
	refused(t, err)
	// Without an allowlist the redirect is followed as before
	world.Add("evil.example", "/x", page("<html></html>"))
	got, err := f.Page(context.Background(), "https://www.swissmilk.ch/a/")
	if err != nil || got.URL != "https://evil.example/x" {
		t.Fatalf("%q %v", got.URL, err)
	}
}

// drip is a server that sends prefix at once, then slow one byte at a time, 0.2 s apart.
func drip(world *fetchtest.Net, host, prefix, slow string) {
	world.Serve(host, func(c net.Conn) {
		_, _ = c.Write([]byte(prefix))
		for i := 0; i < len(slow); i++ {
			time.Sleep(200 * time.Millisecond)
			if _, err := c.Write([]byte{slow[i]}); err != nil {
				return
			}
		}
	})
}

// A server that sends one byte at a time can't hold a fetch past its deadline.
func TestDeadlineEndsASlowTrickle(t *testing.T) {
	world := fetchtest.New()
	drip(world, "slow.example", "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: 100000\r\n\r\n", strings.Repeat("x", 50))
	f := world.Fetcher()
	f.TotalTimeout = 600 * time.Millisecond
	started := time.Now()
	_, err := f.Page(context.Background(), "http://slow.example/")
	failed(t, err, "deadline")
	if time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("took %v", time.Since(started))
	}
}

func TestPublicIPv4BehindNAT64IsAllowed(t *testing.T) {
	world := fetchtest.New()
	world.Name("v6.example", "64:ff9b::808:808")
	world.Add("v6.example", "/", page("<html></html>"))
	got, err := world.Fetcher().Page(context.Background(), "https://v6.example/")
	if err != nil || got.URL != "https://v6.example/" {
		t.Fatalf("%v %v", got.URL, err)
	}
}

// Without a deadline from the caller a slow server could hold the request or the import for hours: the whole fetch
// ends after Total.
func TestEveryFetchHasADeadline(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/", page("<html></html>"))
	before := time.Now()
	if _, err := world.Fetcher().Page(context.Background(), "https://public.example/"); err != nil {
		t.Fatal(err)
	}
	deadlines := world.Deadlines()
	if len(deadlines) != 1 {
		t.Fatalf("%d openings", len(deadlines))
	}
	if d := deadlines[0]; d.Before(before.Add(fetch.Total-time.Second)) || d.After(time.Now().Add(fetch.Total)) {
		t.Fatalf("deadline %v", d.Sub(before))
	}
}

func TestDeadlinePassedOpensNothing(t *testing.T) {
	world := fetchtest.New()
	world.Add("public.example", "/", page("<html></html>"))
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := world.Fetcher().Page(ctx, "https://public.example/")
	failed(t, err, "deadline")
	if len(world.Opened()) != 0 {
		t.Fatalf("opened %v", world.Links())
	}
}

func TestDeadlineIsHardInEveryPhase(t *testing.T) {
	for name, c := range map[string]struct{ prefix, slow string }{
		// Headers trickling in
		"headers": {"HTTP/1.1 200 OK\r\n", "X-Slow: " + strings.Repeat("a", 100) + "\r\n\r\n"},
		// A body without length on a closing connection
		"body": {"HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nConnection: close\r\n\r\n", strings.Repeat("x", 100)},
	} {
		t.Run(name, func(t *testing.T) {
			world := fetchtest.New()
			drip(world, "slow.example", c.prefix, c.slow)
			f := world.Fetcher()
			f.TotalTimeout = time.Second
			started := time.Now()
			_, err := f.Page(context.Background(), "http://slow.example/")
			failed(t, err, "deadline")
			if time.Since(started) > 2*time.Second {
				t.Fatalf("took %v", time.Since(started))
			}
		})
	}
}

func TestACancelledFetchGivesItsError(t *testing.T) {
	world := fetchtest.New()
	drip(world, "slow.example", "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nConnection: close\r\n\r\n", strings.Repeat("x", 100))
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := world.Fetcher().Page(ctx, "http://slow.example/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
}

func TestTextInThePagesCharset(t *testing.T) {
	for name, c := range map[string]struct{ kind, body, want string }{
		"utf-8":    {"text/html; charset=utf-8", "Rösti", "Rösti"},
		"none":     {"text/html", "Rösti", "Rösti"},
		"latin1":   {"text/html; charset=ISO-8859-1", "R\xf6sti", "Rösti"},
		"unknown":  {"text/html; charset=nope", "Rösti", "Rösti"},
		"broken":   {"text/html", "R\xffsti", "R\ufffdsti"},
		"trailing": {"text/html; charset=utf-8; x=y", "Rösti", "Rösti"},
	} {
		if got := (fetch.Page{ContentType: c.kind, Body: []byte(c.body)}).Text(); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}
