package dnsupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func managedRule() Rule {
	return Rule{ID: "unit", Profile: "mock", Zone: "example.org", Name: "edge", Family: "A+AAAA", ServiceID: "service", Probe: "tcp", EntryGroup: "group", MaxAnswers: 2, Enabled: true}
}

func TestDNSSetAuthorizations(t *testing.T) {
	r := managedRule()
	for _, change := range []func(*Rule){
		func(x *Rule) { x.Nodes = []string{"a"} },
		func(x *Rule) { x.EntryGroup = "" }, func(x *Rule) { x.ServiceID = "" },
		func(x *Rule) { x.Probe = "http" }, func(x *Rule) { x.FailSeconds = -1 },
		func(x *Rule) { x.RecoverSeconds = 86401 }, func(x *Rule) { x.MaxAnswers = 17 },
		func(x *Rule) { x.Name = "*" }, func(x *Rule) { x.Family = "CNAME" },
	} {
		x := r
		change(&x)
		if x.Valid() {
			t.Fatalf("invalid rule %+v", x)
		}
	}
	if !r.Valid() || !slices.Equal(r.Families(), []string{"A", "AAAA"}) {
		t.Fatal(r)
	}
	r.Name = "@"
	if r.FQDN() != r.Zone {
		t.Fatal(r.FQDN())
	}
}
func TestDNSWebhookSetsAndLegacy(t *testing.T) {
	type payload struct {
		Zone, Name, Type, Owner, Address string
		Addresses                        []string
	}
	bodies := make(chan payload, 4)
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var v payload
		if req.Method != "POST" || req.Header.Get("Authorization") != "Bearer sample-token" || json.NewDecoder(req.Body).Decode(&v) != nil {
			t.Error("invalid webhook request")
			w.WriteHeader(400)
			return
		}
		bodies <- v
		if req.URL.Path != "/" {
			http.Redirect(w, req, "/", 307)
		}
	}))
	defer h.Close()
	old := http.DefaultTransport
	http.DefaultTransport = h.Client().Transport
	defer func() { http.DefaultTransport = old }()
	r := managedRule()
	c := Credential{Provider: "webhook", Secret: h.URL, Key: "sample-token"}
	a, b, v := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("2001:db8::1")
	send := func(f string, ips ...netip.Addr) error { return ApplySet(context.Background(), c, r, f, ips) }
	if send("A") == nil || send("A", a, a) == nil || send("A", v) == nil || send("AAAA", a) == nil || send("A", a, b, v) == nil || send("A", netip.MustParseAddr("192.168.0.1")) == nil || len(bodies) > 0 {
		t.Fatal("invalid addresses sent")
	}
	if err := send("A", a, b); err != nil {
		t.Fatal(err)
	}
	if body := <-bodies; body.Name != "edge" || body.Zone != "example.org" || body.Type != "A" || body.Address != "" || body.Owner != "hopaxis:unit" || !slices.Equal(body.Addresses, []string{a.String(), b.String()}) {
		t.Fatal(body)
	}
	if err := send("AAAA", v); err != nil {
		t.Fatal(err)
	}
	if body := <-bodies; body.Owner == "" || body.Type != "AAAA" || len(body.Addresses) != 1 {
		t.Fatal(body)
	}
	r = Rule{Profile: "mock", Zone: r.Zone, Name: r.Name, Family: "A", Nodes: []string{"a"}, Enabled: true}
	if err := Apply(context.Background(), c, r, a); err != nil {
		t.Fatal(err)
	}
	if body := <-bodies; body.Address != a.String() || body.Owner != "" || body.Addresses != nil {
		t.Fatal(body)
	}
	c.Secret += "/private-link"
	if err := send("A", a); err == nil || strings.Contains(err.Error(), "private-link") || len(bodies) != 1 {
		t.Fatal("redirect followed or secret leaked", err)
	}
}

type mockCF struct {
	t      *testing.T
	rows   []cfRecord
	events []string
	fault  string
}

func (m *mockCF) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.cloudflare.com" || req.Header.Get("Authorization") != "Bearer token" {
		return nil, errors.New("bad request")
	}
	response := func(data any, n int) (*http.Response, error) {
		raw, _ := json.Marshal(map[string]any{"success": true, "result": data, "result_info": map[string]int{"total_count": n}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	}
	const zones = "/client/v4/zones"
	const records = zones + "/zone/dns_records"
	switch req.Method + " " + req.URL.Path {
	case "GET " + zones:
		if req.URL.Query().Get("name") != "example.org" {
			m.t.Error(req.URL)
		}
		return response([]cfRecord{{Name: "example.org", ID: "zone"}}, 1)
	case "GET " + records:
		if req.URL.Query().Get("name") != "edge.example.org" {
			m.t.Error(req.URL)
		}
		n := len(m.rows)
		if m.fault == "incomplete" {
			n++
		}
		return response(m.rows, n)
	case "POST " + records:
		var v cfRecord
		if json.NewDecoder(req.Body).Decode(&v) != nil || v.Type != "A" || v.Name != "edge.example.org" || v.Comment != "hopaxis:unit:"+v.Content || v.TTL != 300 || v.Proxied {
			m.t.Error(v)
		}
		m.events = append(m.events, "add "+v.Content)
		if m.fault == "reject" || (m.fault == "partial" && len(m.events) == 2) {
			return nil, errors.New("secret upstream details")
		}
		v.ID = "new" + strconv.Itoa(len(m.events))
		if m.fault != "lost" {
			m.rows = append(m.rows, v)
		}
		if m.fault == "changed" {
			m.rows[0].ID = "changed"
		}
		return response(v, 1)
	case "DELETE " + records + "/old":
		m.events = append(m.events, "remove old")
		m.rows = slices.DeleteFunc(m.rows, func(r cfRecord) bool { return r.ID == "old" })
		return response(map[string]string{"id": "old"}, 1)
	}
	m.t.Errorf("unexpected %s %v", req.Method, req.URL)
	return nil, errors.New("unexpected")
}

func TestDNSCloudflareOwnershipAndRetry(t *testing.T) {
	prev := http.DefaultTransport
	defer func() { http.DefaultTransport = prev }()
	r := managedRule()
	old := cfRecord{ID: "old", Name: r.FQDN(), Type: "A", Content: "192.0.2.1", Comment: "hopaxis:unit:192.0.2.1"}
	foreign := cfRecord{ID: "other", Name: r.FQDN(), Type: "AAAA", Content: "2001:db8::1"}
	send := func() error {
		return ApplySet(context.Background(), Credential{Provider: "cloudflare", Secret: "token"}, r, "A", []netip.Addr{netip.MustParseAddr("192.0.2.2")})
	}
	for _, fault := range []string{"foreign", "edited", "incomplete", "proxied", "cname", "reject", "lost", "changed", "success"} {
		t.Run(fault, func(t *testing.T) {
			mock := &mockCF{t: t, rows: []cfRecord{old, foreign}, fault: fault}
			http.DefaultTransport = mock
			switch fault {
			case "foreign":
				mock.rows[0].Comment = "hopaxis:other:192.0.2.1"
			case "edited":
				mock.rows[0].Content = "192.0.2.3"
			case "proxied":
				mock.rows[0].Proxied = true
			case "cname":
				mock.rows[0].Type = "CNAME"
			}
			err := send()
			switch fault {
			case "success":
				if err != nil || send() != nil || !slices.Equal(mock.events, []string{"add 192.0.2.2", "remove old"}) || len(mock.rows) != 2 || mock.rows[0] != foreign {
					t.Fatal(mock, err)
				}
			case "reject", "lost", "changed":
				if err == nil || strings.Contains(err.Error(), "secret") || !slices.Equal(mock.events, []string{"add 192.0.2.2"}) {
					t.Fatal(mock, err)
				}
			default:
				if err == nil || len(mock.events) != 0 {
					t.Fatal(mock, err)
				}
			}
		})
	}
	mock := &mockCF{t: t, rows: []cfRecord{old, foreign}, fault: "partial"}
	http.DefaultTransport = mock
	ips := []netip.Addr{netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3")}
	syncBoth := func() error {
		return ApplySet(context.Background(), Credential{Provider: "cloudflare", Secret: "token"}, r, "A", ips)
	}
	if syncBoth() == nil || len(mock.rows) != 3 || mock.rows[0] != old {
		t.Fatal("partial write removed old value", mock)
	}
	mock.fault = ""
	if err := syncBoth(); err != nil || !slices.Equal(mock.events, []string{"add 192.0.2.2", "add 192.0.2.3", "add 192.0.2.3", "remove old"}) || len(mock.rows) != 3 || mock.rows[0] != foreign {
		t.Fatal("retry duplicated or removed an unrelated value", err, mock)
	}
}
