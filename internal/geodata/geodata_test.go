package geodata

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"slices"
	"testing"
)

func TestOfflineIndex(t *testing.T) {
	d, e := Builtin()
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("%+v", d.Metadata())
	for _, s := range []string{"114.114.114.114", "223.5.5.5", "119.29.29.29", "2400:3200::1", "240c::6666", "8.8.8.8", "2001:4860:4860::8888", "1.1.1.1", "192.0.2.11", "10.10.10.10", "fd00::1"} {
		t.Log(s, d.Lookup(netip.MustParseAddr(s)))
	}
	for address, want := range map[string]Result{
		"223.5.5.5":            {Kind: "region", Country: "CN", Province: "ZJ", ASN: 45102},
		"2400:3200::1":         {Kind: "region", Country: "CN", Province: "ZJ", ASN: 45102},
		"240c::6666":           {Kind: "region", Country: "CN", Province: "BJ", ASN: 138164},
		"8.8.8.8":              {Kind: "region", Country: "US", ASN: 15169},
		"2001:4860:4860::8888": {Kind: "region", Country: "CA", ASN: 15169},
		"192.0.2.1":            {Kind: "reserved"}, "fc00::1": {Kind: "private"}, "127.0.0.1": {Kind: "private"},
	} {
		if actual := d.Lookup(netip.MustParseAddr(address)); actual != want {
			t.Fatal(address, actual, want)
		}
	}
	if (*Database)(nil).Lookup(netip.MustParseAddr("223.5.5.5")).Kind != "unavailable" {
		t.Fatal("missing index")
	}
	for _, q := range []Selection{{Mainland: true}, {Provinces: []string{"GD"}}, {ASNs: []uint32{15169}}} {
		result, e := d.Select(q)
		if e != nil {
			t.Fatal(e)
		}
		t.Log(q, len(result.IPv4), len(result.IPv6))
		if len(result.IPv4) == 0 || len(result.IPv6) == 0 {
			t.Fatal(q)
		}
	}
}
func TestOfflineSelectionExceptions(t *testing.T) {
	d, e := Builtin()
	if e != nil {
		t.Fatal(e)
	}
	sets, e := d.Select(Selection{Add: []string{"192.0.2.0/24", "192.0.2.0/26", "fd00:12::/48"}, Exclude: []string{"192.0.2.3/32", "192.0.2.4/30", "fd00:12::1/128"}})
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 256; i++ {
		for _, s := range []string{fmt.Sprintf("192.0.2.%d", i), fmt.Sprintf("fd00:12::%x", i)} {
			v := netip.MustParseAddr(s)
			p := sets.IPv4
			if v.Is6() {
				p = sets.IPv6
			}
			if got := slices.ContainsFunc(p, func(q netip.Prefix) bool { return q.Contains(v) }); got != (v.Is6() && i != 1 || v.Is4() && (i < 3 || i > 7)) {
				t.Fatal(s, got)
			}
		}
	}
	for _, q := range []Selection{{Mainland: true, Provinces: []string{"GD"}}, {Provinces: []string{"XX"}}, {ASNs: []uint32{0}}, {Add: []string{"0.0.0.0/0"}}, {Exclude: []string{"fd00::1/64"}}} {
		if _, e = d.Select(q); e == nil {
			t.Fatal("invalid", q)
		}
	}
}
func TestOfflineTamper(t *testing.T) {
	for _, b := range [][]byte{nil, packed[:len(packed)-1], append(slices.Clone(packed), 1)} {
		if _, e := Load(b, fmt.Sprintf("%x", sha256.Sum256(b))); e == nil {
			t.Fatal("invalid payload accepted")
		}
	}
	if _, e := Load(packed, ""); e == nil {
		t.Fatal("missing verification")
	}
}
