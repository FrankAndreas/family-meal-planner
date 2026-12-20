// Package fetchtest is a world for tests of everything that fetches links: a fake DNS and a fake web behind a real
// fetch.Fetcher, so the whole path runs (the checks of the dialler, HTTP and TLS) with no connection to the real
// network. Names map to addresses, and (host, target) to answers.
package fetchtest

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
)

// Public is the address names added by Add get: a public one.
const Public = "93.184.216.34"

// Response is what a server answers.
type Response struct {
	Status int
	Header map[string]string
	Body   []byte
	// Delay is how long the server takes to answer
	Delay time.Duration
}

// Opened is a request the fake web received.
type Opened struct {
	Host, IP, Target string
	// TLS: it came over HTTPS (port 443)
	TLS bool
}

// Net is the fake internet.
type Net struct {
	mu    sync.Mutex
	dns   map[string][]netip.Addr
	pages map[string]Response
	raw   map[string]func(net.Conn)
	// dynamic answers what no page was added for
	dynamic map[string]func(target string) Response
	// Lookups counts the names asked for
	lookups   map[string]int
	opened    []Opened
	deadlines []time.Time
	ca        *x509.Certificate
	caKey     *ecdsa.PrivateKey
	roots     *x509.CertPool
	leaves    map[string]*tls.Certificate
}

// New is a fake internet with the names the Python tests use: public.example (public), inside.example (10.1.1.1),
// nas.local (192.168.1.10) and nat64.example (a NAT64 name for 192.168.1.10).
func New() *Net {
	n := &Net{
		dns: map[string][]netip.Addr{}, pages: map[string]Response{}, raw: map[string]func(net.Conn){}, dynamic: map[string]func(string) Response{},
		lookups: map[string]int{}, leaves: map[string]*tls.Certificate{},
	}
	n.Name("public.example", Public)
	n.Name("inside.example", "10.1.1.1")
	n.Name("nas.local", "192.168.1.10")
	n.Name("nat64.example", "64:ff9b::c0a8:10a")
	return n
}

// Name makes the name resolve to exactly these addresses.
func (n *Net) Name(host string, addresses ...string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	list := make([]netip.Addr, len(addresses))
	for i, a := range addresses {
		list[i] = netip.MustParseAddr(a)
	}
	n.dns[host] = list
}

// Add makes GET host+target answer; a host that has no name yet gets a public address.
func (n *Net) Add(host, target string, r Response) {
	n.mu.Lock()
	if _, ok := n.dns[host]; !ok {
		n.dns[host] = []netip.Addr{netip.MustParseAddr(Public)}
	}
	n.mu.Unlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	if r.Status == 0 {
		r.Status = http.StatusOK
	}
	n.pages[host+" "+target] = r
}

// Serve hands every connection to host to handler, which speaks HTTP (or something worse) itself; the connection is
// the server's end, after the request was read.
func (n *Net) Serve(host string, handler func(net.Conn)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.dns[host]; !ok {
		n.dns[host] = []netip.Addr{netip.MustParseAddr(Public)}
	}
	n.raw[host] = handler
}

// Dynamic makes answer the pages of host that were not added; answer may be called by many requests at once.
func (n *Net) Dynamic(host string, answer func(target string) Response) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.dns[host]; !ok {
		n.dns[host] = []netip.Addr{netip.MustParseAddr(Public)}
	}
	n.dynamic[host] = answer
}

// Opened lists the requests received, in order.
func (n *Net) Opened() []Opened {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Opened(nil), n.opened...)
}

// Links lists the addresses requested, as "scheme://host/target".
func (n *Net) Links() []string {
	var out []string
	for _, o := range n.Opened() {
		scheme := "http"
		if o.TLS {
			scheme = "https"
		}
		out = append(out, scheme+"://"+o.Host+o.Target)
	}
	return out
}

// Lookups says how often the name was looked up.
func (n *Net) Lookups(host string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lookups[host]
}

// Deadlines are the deadlines of the contexts the connections were made with.
func (n *Net) Deadlines() []time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]time.Time(nil), n.deadlines...)
}

// Fetcher is a real fetcher on this internet.
func (n *Net) Fetcher() *fetch.Fetcher {
	n.mu.Lock()
	if n.roots == nil {
		n.makeCA()
	}
	n.mu.Unlock()
	return &fetch.Fetcher{Resolve: n.Resolve, Dial: n.Dial, TLS: &tls.Config{RootCAs: n.roots}}
}

// Resolve is the fake DNS.
func (n *Net) Resolve(_ context.Context, host string) ([]netip.Addr, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.lookups[host]++
	addresses, ok := n.dns[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return addresses, nil
}

// Dial connects to the fake web, whatever the address (it is recorded).
func (n *Net) Dial(ctx context.Context, _, address string) (net.Conn, error) {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		n.mu.Lock()
		n.deadlines = append(n.deadlines, deadline)
		n.mu.Unlock()
	}
	client, server := net.Pipe()
	go n.serve(server, ap)
	return client, nil
}

func (n *Net) serve(conn net.Conn, ap netip.AddrPort) {
	defer conn.Close()
	secure := ap.Port() == 443
	if secure {
		tlsConn := tls.Server(conn, &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			return n.leaf(h.ServerName)
		}})
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
	}
	reader := bufio.NewReader(conn)
	request, err := http.ReadRequest(reader)
	if err != nil {
		return
	}
	host := request.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	n.mu.Lock()
	n.opened = append(n.opened, Opened{Host: host, IP: ap.Addr().String(), Target: request.RequestURI, TLS: secure})
	raw := n.raw[host]
	answer, found := n.pages[host+" "+request.RequestURI]
	dynamic := n.dynamic[host]
	n.mu.Unlock()
	if raw != nil {
		raw(conn)
		return
	}
	if !found && dynamic != nil {
		answer, found = dynamic(request.RequestURI), true
		if answer.Status == 0 {
			answer.Status = http.StatusOK
		}
	}
	if !found {
		answer = Response{Status: http.StatusNotFound}
	}
	time.Sleep(answer.Delay)
	var out strings.Builder
	fmt.Fprintf(&out, "HTTP/1.1 %d %s\r\n", answer.Status, http.StatusText(answer.Status))
	for k, v := range answer.Header {
		fmt.Fprintf(&out, "%s: %s\r\n", k, v)
	}
	fmt.Fprintf(&out, "Content-Length: %s\r\nConnection: close\r\n\r\n", strconv.Itoa(len(answer.Body)))
	_, _ = conn.Write(append([]byte(out.String()), answer.Body...))
}

// makeCA makes the certificate authority the fetcher trusts. mu is held.
func (n *Net) makeCA() {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fetchtest"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, _ := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	n.ca, _ = x509.ParseCertificate(der)
	n.caKey = key
	n.roots = x509.NewCertPool()
	n.roots.AddCert(n.ca)
}

// leaf is the certificate of a host name, signed by the fake authority.
func (n *Net) leaf(name string) (*tls.Certificate, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if c, ok := n.leaves[name]; ok {
		return c, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), DNSNames: []string{name},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, n.ca, &key.PublicKey, n.caKey)
	if err != nil {
		return nil, err
	}
	c := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	n.leaves[name] = c
	return c, nil
}
