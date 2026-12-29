package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestStatusBoardPublication(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	if _, e := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Error: "secret-example"}}); e != nil {
		t.Fatal(e)
	}
	guest := testConsole(t, s)
	guest.call(t, "GET /public/status", "", 404)
	guest.call(t, "GET /statusboard", "", 401)
	guest.call(t, "POST /statusboard", "{}", 401)
	admin := guest.login(t)
	const publish = `{"enabled":true,"revision":1,"items":[{"kind":"node","id":"a","alias":"公开 A"}]}`
	admin.call(t, "POST /statusboard", strings.Replace(publish, `"revision":1`, `"revision":0`, 1), 409)
	for _, bad := range []string{
		`{"enabled":true,"revision":1}`,
		`{"enabled":true,"revision":1,"items":[{"kind":"node","id":"a","alias":"East"},{"kind":"node","id":"ix","alias":"EAST"}]}`,
		strings.Replace(publish, `"id":"a"`, `"id":"missing"`, 1),
		strings.Replace(publish, `"kind":"node"`, `"kind":"service"`, 1),
		strings.Replace(publish, "公开 A", "10.1.0.1", 1),
		strings.Replace(publish, "公开 A", "a", 1),
	} {
		admin.call(t, "POST /statusboard", bad, 422)
	}
	guest.call(t, "GET /public/status", "", 404)
	admin.call(t, "POST /statusboard", publish, 200)
	b, _ := guest.call(t, "GET /public/status", "", 200)
	var pub boardPublication
	if e := json.Unmarshal(b, &pub); e != nil {
		t.Fatal(e)
	}
	if len(pub.Items) != 1 || pub.Items[0].Alias != "公开 A" || pub.Items[0].State != "degraded" || pub.Items[0].Days[boardDays-1].Total == 0 {
		t.Fatal(string(b))
	}
	for _, private := range []string{`"id"`, `"ix"`, "10.1.0.", "secret-example", "error", "token", "revision", "usage", "events"} {
		if strings.Contains(string(b), private) {
			t.Fatalf("unexpected public field %q", private)
		}
	}
	pub.At = time.Now().Add(-120 * time.Second)
	if e := s.db.Update(func(tx *sql.Tx) error { return persist.Save(tx, boardPublicKey, pub) }); e != nil {
		t.Fatal(e)
	}
	guest.call(t, "GET /public/status", "", 503)
	admin.call(t, "GET /statusboard", "", 200)
	guest.call(t, "GET /public/status", "", 200)
	admin.call(t, "POST /statusboard", `{"enabled":false}`, 200)
	guest.call(t, "GET /public/status", "", 404)
}

func TestStatusBoardRecreate(t *testing.T) {
	s, c := fixture(t)
	guest := testConsole(t, s)
	if e := s.configureBoard(boardConfig{Enabled: true, Revision: 1, Items: []boardItem{{"node", "a", "入口一"}}}); e != nil {
		t.Fatal(e)
	}
	guest.call(t, "GET /public/status", "", 200)
	if j := submit(t, s, spec.Catalog{Nodes: c.Nodes[1:]}, 1); j.Status != "succeeded" {
		t.Fatal(j)
	}
	guest.call(t, "GET /public/status", "", 404)
	if j := submit(t, s, c, 2); j.Status != "succeeded" {
		t.Fatal(j)
	}
	view, e := s.recordBoard(time.Now().UTC())
	if e != nil || view.Config.Enabled || len(view.Config.Items) != 0 {
		t.Fatal(view, e)
	}
	guest.call(t, "GET /public/status", "", 404)
}

func TestStatusBoardRollup(t *testing.T) {
	var h boardMonitor
	at := time.Date(2026, 1, 31, 23, 59, 0, 0, time.UTC)
	update := func(d time.Duration, state string, alert bool) {
		issues := map[string]string{}
		if alert {
			issues["case"] = "incident"
		}
		h.update(at.Add(d), map[string]string{"a": state, "inactive": "disabled", "other": "waiting"}, issues)
	}
	update(0, "up", false)
	update(time.Second, "down", true)
	update(2*time.Second, "down", true)
	update(time.Minute, "degraded", true)
	update(3*time.Minute, "up", false)
	day := h.Resources["a"].Days
	if day[5] != (boardCount{1, 1}) || day[6] != (boardCount{1, 2}) || h.Resources["inactive"].Days[6].Total != 0 || h.Resources["other"].Days[6].Total != 0 {
		t.Fatal(h.Resources)
	}
	if len(h.Events) != 2 || !h.Events[0].Ended || h.Events[1].Ended {
		t.Fatal(h.Events)
	}
	update(8*24*time.Hour, "down", true)
	if day := h.Resources["a"].Days; day != ([7]boardCount{6: {0, 1}}) {
		t.Fatal(day)
	}
}

func TestStatusBoardService(t *testing.T) {
	now := time.Now()
	st := spec.State{Nodes: []spec.NodeStatus{
		{ID: "a", Enrolled: true, LastSeen: &now, Online: true},
		{ID: "ix", Enrolled: true, LastSeen: &now, Online: true},
		{ID: "exit", Enrolled: true, LastSeen: &now, Online: false},
	}, Catalog: spec.Catalog{
		Templates: []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}},
		Services:  []spec.Service{{ID: "via", TemplateID: "t"}, {ID: "paused", TemplateID: "t", Disabled: true}},
	}}
	check := func(want string) {
		t.Helper()
		got := boardStates(st)
		if got["service/via"] != want || got["service/paused"] != "disabled" {
			t.Fatal(got)
		}
	}
	check("up")
	st.Nodes[1].LastSeen = nil
	check("waiting")
	st.Nodes[1].LastSeen = &now
	st.Catalog.Templates[0].Policy = &spec.ExitPolicy{Exits: []string{"ix", "exit"}}
	check("degraded")
	st.Nodes[1].Online = false
	check("down")
	st.Nodes[1].LastSeen = nil
	check("waiting")
}
