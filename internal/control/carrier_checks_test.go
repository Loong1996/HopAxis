package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCarrierScopedAuthorization(t *testing.T) {
	s, c := fixture(t)
	a, x := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "managed", Protocol: "both", Driver: "gost", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	submit(t, s, c, 1)
	guest := testConsole(t, s)
	guest.call(t, "GET /observe/carriers", "", 401)
	admin := guest.login(t)
	read := func() carrierView {
		t.Helper()
		raw, _ := admin.call(t, "GET /observe/carriers", "", 200)
		if bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("password")) || bytes.Contains(raw, []byte("BEGIN CERTIFICATE")) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
			t.Fatal("secret in response")
		}
		var v carrierView
		settlementCheck(t, json.Unmarshal(raw, &v))
		if len(v.Branches) != 1 {
			t.Fatal("no independent branch", len(v.Branches))
		}
		return v
	}
	post := func(q carrierRequest, status int) []byte {
		return inventoryPost(t, admin, "/observe/carriers", q, status)
	}
	first := read()
	if first.Branches[0].Runtime || first.Branches[0].Approved {
		t.Fatal("legacy peer accepted")
	}
	permit := first.Branches[0].Path
	tick := func(node string, allow bool, sample *spec.CarrierResult) *spec.CarrierCommand {
		t.Helper()
		peer := a
		if node == "ix" {
			peer = x
		}
		r := spec.Report{Status: spec.NodeStatus{ID: node, Drivers: []string{"native", "gost-relay", spec.HealthFeature, spec.CarrierFeature}}, Carrier: sample}
		if allow {
			r.HealthChecks = &spec.HealthReport{Manifest: &spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Carriers: []spec.CarrierPath{permit}}}}
		}
		reply, e := s.exchange(peer, r)
		settlementCheck(t, e)
		return reply.Carrier
	}
	command := func(action string) carrierRequest {
		list := read()
		branch := list.Branches[0]
		return carrierRequest{Action: action, Revision: list.Revision, Version: list.Version, Branch: branch.ID, Signature: branch.Signature, Protocol: "tcp", Mode: "probe", Confirm: true}
	}
	tick("a", true, nil)
	post(command("enable"), 409)
	tick("ix", true, nil)
	post(command("preview"), 403)
	enable := command("enable")
	enable.Minutes = 1
	post(enable, 422)
	enable.Minutes = 5
	post(enable, 200)
	hostile := command("preview")
	hostile.Branch = "forged"
	post(hostile, 404)
	hostile = command("preview")
	hostile.Signature = "stale"
	post(hostile, 409)
	hostile = command("preview")
	hostile.Mode = "speed"
	hostile.Profile = spec.SpeedProfile{Mbps: 101, Seconds: 2}
	post(hostile, 422)
	admin.call(t, "POST /observe/carriers", `{"action":"preview","target":"attacker-controlled"}`, 400)
	preview := func() carrierRequest {
		t.Helper()
		raw := post(command("preview"), 200)
		var p struct{ Ticket string }
		settlementCheck(t, json.Unmarshal(raw, &p))
		return carrierRequest{Action: "start", Ticket: p.Ticket, Confirm: true}
	}
	q := preview()
	inventoryPost(t, guest.login(t), "/observe/carriers", q, 409)
	q = preview()
	post(q, 200)
	post(q, 409)
	sender := tick("a", false, nil)
	receiver := tick("ix", false, nil)
	if sender == nil || receiver == nil || sender.Start || receiver.Start || sender.Secret == "" || len(sender.Listeners) != 1 || len(receiver.Listeners) != 1 {
		t.Fatal("bad authorization stage")
	}
	onDisk, e := loadCarriers(s.db)
	settlementCheck(t, e)
	raw, e := json.Marshal(onDisk)
	settlementCheck(t, e)
	if bytes.Contains(raw, []byte(sender.Secret)) || bytes.Contains(raw, []byte(sender.Listeners[0].Tunnel.Password)) {
		t.Fatal("ephemeral material persisted")
	}
	tick("a", false, &spec.CarrierResult{ID: sender.ID, Phase: "done"})
	if history := read().History; len(history) != 1 || history[0].Code != "invalid" {
		t.Fatal("accepted a premature result")
	}
	post(preview(), 200)
	run := read().Active
	s.carrierTick(run.Expires.Add(time.Second))
	if r := read().History[0]; r.Status == "succeeded" || r.Code != "timeout" {
		t.Fatal("expired case", r)
	}
	s.mu.Lock()
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		book, e := loadCarriers(tx)
		if e != nil {
			return e
		}
		cfg := book.Enabled[enable.Branch]
		cfg.Next = time.Now().Unix() - 1
		book.Enabled[enable.Branch] = cfg
		return persist.Save(tx, carrierKey, book)
	}))
	s.carrier.next = 0
	s.mu.Unlock()
	s.carrierTick(time.Now())
	candidate := read().Active
	if candidate == nil || candidate.Branch != enable.Branch || candidate.Mode != "probe" {
		t.Fatal("scheduled check was not sent")
	}
	post(carrierRequest{Action: "stop", ID: candidate.ID}, 200)
	if reply := tick("a", false, &spec.CarrierResult{ID: candidate.ID, Phase: "done"}); reply != nil {
		t.Fatal("cancelled task redelivered")
	}
	post(command("disable"), 200)
	view := read()
	if view.Branches[0].Enabled || view.Active != nil || !slices.ContainsFunc(view.History, func(r carrierSummary) bool { return r.Status == "cancelled" }) {
		t.Fatal("stop/disable not reflected")
	}
}
