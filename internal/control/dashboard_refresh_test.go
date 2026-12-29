package control

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDashboardRefreshConsistency(t *testing.T) {
	s, cat := fixture(t)
	peer := join(t, s, "a")
	guest := testConsole(t, s)
	admin := guest.login(t)
	read := func(client webClient, known, mode string) dashboardResponse {
		t.Helper()
		raw, _ := client.call(t, "GET /state", "", 200, func(r *http.Request) {
			if mode != "" || known != "" {
				r.Header.Set("X-HopAxis-State", dashboardProtocol+" "+known)
			}
		})
		var d dashboardResponse
		if err := json.Unmarshal(raw, &d); err != nil || d.Refresh.Mode != mode || (mode != "" && d.Refresh.Token == "") {
			t.Fatalf("refresh mode %q, want %q: %v", d.Refresh.Mode, mode, err)
		}
		if (mode == "full" || mode == "") != (len(d.Catalog.Nodes) > 0 && len(d.History) > 0) || len(d.Nodes) != 2 || len(d.Jobs) == 0 {
			t.Fatal("wrong projection", mode)
		}
		if mode == "" && (d.Refresh.Token != "" || bytes.Contains(raw, []byte(`"refresh":`))) {
			t.Fatal("default contract changed")
		}
		return d
	}
	today := time.Now().UTC().Format(time.DateOnly)
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	send := func(b spec.Batch) {
		t.Helper()
		r, err := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", RXRate: 12345}, Batch: &b})
		if err != nil || r.Ack != b.ID {
			t.Fatal("batch", r, err)
		}
	}
	row := func(day string, rx uint64) spec.Batch {
		return spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{NodeID: "a", Day: day, Role: "entry", ListenerID: "test", ServiceID: "trial", RX: rx}}}
	}
	send(row(yesterday, 100))
	first := read(admin, "", "full")
	if len(first.Usage) != 1 || first.Usage[0].Day != yesterday {
		t.Fatal("incomplete first response")
	}
	token := first.Refresh.Token
	unchanged := read(admin, token, "unchanged")
	if len(unchanged.Usage) != 0 || unchanged.Refresh.Token != token {
		t.Fatal("idle poll resent usage")
	}
	packet := row(today, 13)
	send(packet)
	now := read(admin, token, "today")
	if len(now.Usage) != 1 || now.Usage[0].Day != today || now.Usage[0].RX != 13 || now.Nodes[0].RXRate != 12345 || now.Refresh.Token == token {
		t.Fatal("incomplete daily refresh")
	}
	token = now.Refresh.Token
	send(packet)
	read(admin, token, "unchanged")
	send(row(today, 20))
	now = read(admin, token, "today")
	if len(now.Usage) != 1 || now.Usage[0].RX != 33 {
		t.Fatal("a delta must replace rather than add a UTC bucket")
	}
	token = now.Refresh.Token
	send(row(yesterday, 3))
	late := read(admin, token, "full")
	if len(late.Usage) != 2 || late.Usage[1].RX != 103 {
		t.Fatal("late usage was hidden")
	}
	token = late.Refresh.Token
	other := guest.login(t)
	if read(other, token, "full").Refresh.Token == token {
		t.Fatal("cursor crossed login sessions")
	}
	read(admin, token, "unchanged")
	read(admin, "", "")
	cat.Nodes[0].Name = "new"
	submit(t, s, cat, first.Revision)
	changed := read(admin, token, "full")
	if changed.Catalog.Nodes[0].Name != "new" || changed.Refresh.Token == token {
		t.Fatal("stale catalog")
	}
	token = changed.Refresh.Token
	s.mu.Lock()
	s.dashboard.day = yesterday
	s.mu.Unlock()
	read(admin, token, "full")
	body, _ := admin.call(t, "POST /keys", `{"name":"integration","scope":"read"}`, 200)
	var key struct{ Token string }
	if json.Unmarshal(body, &key) != nil || key.Token == "" {
		t.Fatal("missing read token")
	}
	reader := admin
	reader.token = key.Token
	if v := read(reader, token, ""); v.Fingerprint != "" || len(v.Usage) != 2 || len(v.Keys) != 0 {
		t.Fatal("Bearer inherited browser state")
	}
	guest.call(t, "GET /state", "", 401, func(r *http.Request) { r.Header.Set("X-HopAxis-State", dashboardProtocol+" "+token) })
}
