package geodata

import (
	"net/netip"
	"testing"
)

func TestGeoDetail(t *testing.T) {
	db, e := Builtin()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = details(); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"223.5.5.5", "2400:3200::1", "8.8.8.8"} {
		ip := netip.MustParseAddr(s)
		d := db.Details(ip)
		if d.ASN == 0 || d.ASName == "" || s != "8.8.8.8" && d.City == "" {
			t.Fatal(s, d)
		}
		t.Log(s, d)
	}
	if db.Details(netip.MustParseAddr("10.1.2.3")) != (Detail{}) {
		t.Fatal("private IP")
	}
	copy := *db
	copy.meta.Digest = "another"
	if x := copy.Details(netip.MustParseAddr("223.5.5.5")); x.City != "" || x.ASName != "" {
		t.Fatal("mixed versions")
	}
}
