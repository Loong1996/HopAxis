package dnsupdate

import (
	"context"
	"github.com/libdns/libdns"
	"net/netip"
	"testing"
)

type memoryDNS struct {
	prior  []libdns.Record
	writes int
	value  string
}

func (m *memoryDNS) GetRecords(ctx context.Context, zone string) ([]libdns.Record, error) {
	return m.prior, nil
}
func (m *memoryDNS) SetRecords(ctx context.Context, zone string, rs []libdns.Record) ([]libdns.Record, error) {
	m.writes++
	m.value = rs[0].RR().Data
	return rs, nil
}
func TestIndependentDNS(t *testing.T) {
	ctx := context.Background()
	before := netip.MustParseAddr("192.0.2.1")
	after := netip.MustParseAddr("192.0.2.7")
	r := Rule{Profile: "demo", Name: "entry", Zone: "example.org", Nodes: []string{"one"}, Family: "A"}
	if !r.Valid() {
		t.Fatal("valid configuration rejected")
	}
	if Apply(ctx, Credential{}, r, before) == nil {
		t.Fatal("disabled task accepted")
	}
	a := libdns.Address{Name: r.Name, IP: before}
	mock := &memoryDNS{prior: []libdns.Record{a}}
	if err := syncRecord(ctx, mock, r, before); err != nil || mock.writes != 0 {
		t.Fatal(err, mock)
	}
	if err := syncRecord(ctx, mock, r, after); err != nil || mock.writes != 1 || mock.value != after.String() {
		t.Fatal(err, mock)
	}
	mock.prior = append(mock.prior, a)
	if err := syncRecord(ctx, mock, r, after); err == nil || mock.writes != 1 {
		t.Fatal("multiple records changed")
	}
	for _, s := range []string{"10.0.0.2", "169.254.1.1", "127.0.0.1", "100.64.0.1", "::1", "fd51::a"} {
		if Public(netip.MustParseAddr(s), "A") || Public(netip.MustParseAddr(s), "AAAA") {
			t.Error(s)
		}
	}
}
