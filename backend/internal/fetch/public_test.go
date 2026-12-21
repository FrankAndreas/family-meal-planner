package fetch

import (
	"net/netip"
	"testing"
)

// The truth table is Python 3.14's _public (fetch.py) for each address.
func TestIsPublic(t *testing.T) {
	for _, c := range []struct {
		address string
		public  bool
	}{
		{"8.8.8.8", true},
		{"2a00:1450:4001:80b::200e", true},
		{"127.0.0.1", false},
		{"10.1.2.3", false},
		{"172.16.0.1", false},
		{"172.32.0.1", true},
		{"192.168.1.1", false},
		{"169.254.1.1", false},
		{"100.64.0.1", false},
		{"100.127.255.255", false},
		{"100.128.0.1", true},
		{"0.0.0.0", false},
		{"240.0.0.1", false},
		{"255.255.255.255", false},
		{"192.0.0.9", true},
		{"192.0.0.8", false},
		{"192.0.0.10", true},
		{"198.18.0.1", false},
		{"198.51.100.7", false},
		{"203.0.113.9", false},
		{"192.0.2.1", false},
		{"::1", false},
		{"::", false},
		{"fc00::1", false},
		{"fd00::1", false},
		{"fe80::1", false},
		{"fec0::1", false},
		{"febf::1", false},
		{"::ffff:192.168.1.1", false},
		{"::ffff:127.0.0.1", false},
		{"::ffff:8.8.8.8", true},
		{"64:ff9b::c0a8:101", false},
		{"64:ff9b::808:808", true},
		{"64:ff9b::7f00:1", false},
		{"64:ff9b:1::a00:1", false},
		{"64:ff9b:1::808:808", false},
		{"2002:c0a8:101::1", false},
		{"2002:808:808::1", false},
		{"::192.168.1.1", false},
		{"::8.8.8.8", true},
		{"::2", false},
		{"::0.0.0.1", false},
		{"::ffff:0:c0a8:10a", false},
		{"::ffff:0:808:808", true},
		{"2001:0:4136:e378:8000:63bf:3fff:fdd2", false},
		{"3fff::1", false},
		{"2001:db8::1", false},
		{"2001:3::1", true},
		{"2001:2::1", false},
		{"2001:1::1", true},
		{"2001:1::2", true},
		{"2001:1::3", false},
		{"2001:4:112::1", true},
		{"2001:20::1", true},
		{"2001:30::1", true},
		{"2001:4860:4860::8888", true},
		{"100::1", false},
		{"100:0:0:1::1", true},
		{"2606:4700::1111", true},
		// Python lets multicast pass as "global"; a web server is never there
		{"224.0.0.1", false},
		{"ff02::1", false},
	} {
		if got := IsPublic(netip.MustParseAddr(c.address)); got != c.public {
			t.Errorf("IsPublic(%s) = %v, want %v", c.address, got, c.public)
		}
	}
	if IsPublic(netip.Addr{}) {
		t.Error("an invalid address is not public")
	}
	// A zone is no way around the check
	if IsPublic(netip.MustParseAddr("fe80::1%eth0")) {
		t.Error("zone")
	}
}
