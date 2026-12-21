package fetch

import "net/netip"

func prefixes(texts ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(texts))
	for i, t := range texts {
		out[i] = netip.MustParsePrefix(t)
	}
	return out
}

func within(a netip.Addr, list []netip.Prefix) bool {
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// The blocks that are not globally reachable, as Python 3.14's ipaddress lists them (is_private), with the
// exceptions inside them that are reachable.
var (
	privateV4 = prefixes("0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
		"192.0.0.170/31", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"240.0.0.0/4", "255.255.255.255/32")
	exceptionsV4 = prefixes("192.0.0.9/32", "192.0.0.10/32")
	cgnat        = netip.MustParsePrefix("100.64.0.0/10")

	privateV6 = prefixes("::1/128", "::/128", "::ffff:0:0/96", "64:ff9b:1::/48", "100::/64", "2001::/23",
		"2001:db8::/32", "2002::/16", "3fff::/20", "fc00::/7", "fe80::/10")
	exceptionsV6 = prefixes("2001:1::1/128", "2001:1::2/128", "2001:3::/32", "2001:4:112::/48", "2001:20::/28",
		"2001:30::/28")

	// IPv6 addresses standing for an IPv4 address, which a gateway at home would reach: NAT64 (RFC 6052), SIIT's
	// IPv4-translated addresses (RFC 2765), and the old IPv4-compatible ::a.b.c.d. Then the IPv4 address must be
	// public too.
	embedding = prefixes("64:ff9b::/96", "::ffff:0:0:0/96", "::/96")
	// Site-local (deprecated, but routed as inside where still set up)
	siteLocal = netip.MustParsePrefix("fec0::/10")
	// Multicast is never a web server (Python lets it pass as "global"; connecting to it fails anyway)
	multicastV4 = netip.MustParsePrefix("224.0.0.0/4")
	multicastV6 = netip.MustParsePrefix("ff00::/8")
)

func publicV4(a netip.Addr) bool {
	private := within(a, privateV4) && !within(a, exceptionsV4)
	return !cgnat.Contains(a) && !private && !multicastV4.Contains(a)
}

// IsPublic is _public: an address on the public internet. Also for an IPv6 form of an IPv4 address (mapped, NAT64,
// SIIT, the old compatible form) the IPv4 address it stands for must be public; 6to4 and Teredo are refused as
// private. An address that is not valid is not public.
func IsPublic(a netip.Addr) bool {
	if !a.IsValid() {
		return false
	}
	a = a.WithZone("")
	if a.Is4() {
		return publicV4(a)
	}
	if a.Is4In6() {
		return publicV4(a.Unmap())
	}
	if within(a, privateV6) && !within(a, exceptionsV6) || siteLocal.Contains(a) || multicastV6.Contains(a) {
		return false
	}
	if within(a, embedding) {
		b := a.As16()
		return publicV4(netip.AddrFrom4([4]byte(b[12:16])))
	}
	return true
}
