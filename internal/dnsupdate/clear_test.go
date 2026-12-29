package dnsupdate

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"testing"
)

func TestDNSClearAuthorizations(t *testing.T) {
	r := managedRule()
	r.SameMember, r.MaxAnswers, r.ClearMissing = true, 1, true
	if !r.Valid() {
		t.Fatal("same member rejected")
	}
	for _, change := range []func(*Rule){
		func(x *Rule) { x.Family = "A" },
		func(x *Rule) { x.SameMember = false },
		func(x *Rule) { x.MaxAnswers = 2 },
		func(x *Rule) { x.AllAddresses = true },
		func(x *Rule) { x.ServiceID = "" },
	} {
		bad := r
		change(&bad)
		if bad.Valid() {
			t.Fatal("invalid clearing rule", bad)
		}
	}
	old := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	active := []netip.Addr{netip.MustParseAddr("2001:db8::1")}
	c := Credential{Provider: "cloudflare", Secret: "token"}
	mock := &mockCF{t: t}
	prev := http.DefaultTransport
	http.DefaultTransport = mock
	defer func() { http.DefaultTransport = prev }()
	ctx := context.Background()
	if ApplySet(ctx, c, r, "A", nil) == nil {
		t.Fatal("ordinary empty update allowed")
	}
	for _, change := range []func(*Rule){
		func(x *Rule) { x.ClearMissing = false }, func(x *Rule) { x.SameMember = false },
		func(x *Rule) { x.Enabled = false }, func(x *Rule) { x.ID = "" },
	} {
		bad := r
		change(&bad)
		if ClearMissing(ctx, c, bad, "A", old, active) == nil {
			t.Fatal("missing permission accepted", bad)
		}
	}
	if ClearMissing(ctx, c, r, "A", nil, active) == nil || ClearMissing(ctx, c, r, "A", old, nil) == nil ||
		ClearMissing(ctx, c, r, "A", old, old) == nil || ClearMissing(ctx, c, r, "AAAA", old, active) == nil ||
		ClearMissing(ctx, c, r, "CNAME", old, active) == nil || ClearMissing(ctx, c, r, "A", old, append(active, active...)) == nil ||
		ClearMissing(ctx, c, r, "A", old, []netip.Addr{netip.MustParseAddr("fd00::1")}) == nil {
		t.Fatal("invalid active or expected addresses")
	}
	if len(mock.events) != 0 {
		t.Fatal("unauthorized change", mock.events)
	}
}

func TestDNSCloudflareClearChecksBothSets(t *testing.T) {
	prev := http.DefaultTransport
	defer func() { http.DefaultTransport = prev }()
	r := managedRule()
	r.SameMember, r.ClearMissing, r.AllAddresses = true, true, true
	old := cfRecord{ID: "old", Name: r.FQDN(), Type: "A", Content: "192.0.2.1", Comment: "hopaxis:unit:192.0.2.1"}
	newIP := cfRecord{ID: "new", Name: r.FQDN(), Type: "AAAA", Content: "2001:db8::1", Comment: "hopaxis:unit:2001:db8::1"}
	other := cfRecord{ID: "other", Name: r.FQDN(), Type: "TXT", Content: "keep me"}
	send := func() error {
		return ClearMissing(context.Background(), Credential{Provider: "cloudflare", Secret: "token"}, r, "A",
			[]netip.Addr{netip.MustParseAddr(old.Content)}, []netip.Addr{netip.MustParseAddr(newIP.Content)})
	}
	for _, fault := range []string{"missing-active", "changed-active", "other-owner", "wrong-old", "proxy", "incomplete", "success"} {
		t.Run(fault, func(t *testing.T) {
			mock := &mockCF{t: t, rows: []cfRecord{old, newIP, other}, fault: fault}
			http.DefaultTransport = mock
			switch fault {
			case "missing-active":
				mock.rows = []cfRecord{old, other}
			case "changed-active":
				mock.rows[1].Content, mock.rows[1].Comment = "2001:db8::2", "hopaxis:unit:2001:db8::2"
			case "other-owner":
				mock.rows[0].Comment = "hopaxis:other:192.0.2.1"
			case "wrong-old":
				mock.rows[0].Content, mock.rows[0].Comment = "192.0.2.3", "hopaxis:unit:192.0.2.3"
			case "proxy":
				mock.rows[1].Proxied = true
			}
			err := send()
			if fault == "success" {
				if err != nil || send() != nil || !slices.Equal(mock.events, []string{"remove old"}) || !slices.Equal(mock.rows, []cfRecord{newIP, other}) {
					t.Fatal("unsafe clear or retry", err, mock)
				}
			} else if err == nil || len(mock.events) != 0 {
				t.Fatal("foreign or incomplete set accepted", err, mock)
			}
		})
	}
}
