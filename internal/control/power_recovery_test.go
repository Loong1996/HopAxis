package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPowerReceiptTimeoutRebootAndSettlement(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	fp := identity.Fingerprint(join(t, s, "a"))
	admin := testConsole(t, s).login(t)
	now := time.Now().UTC()
	id := identity.Random()
	p := &powerPolicy{powerRule: powerRule{Stage: "issued", Threshold: 900, Period: "2026-11-01"}, Identity: fp, Boot: strings.Repeat("a", 64), Permit: strings.Repeat("b", 64), ClaimedUntil: "2026-12-01", Challenge: &spec.PowerChallenge{ID: id, Expires: now.Unix() - 1, Reading: 1000}}
	if err := persist.Save(s.db, powerBookKey, powerBook{"a": p}); err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileMissingPower(now); err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileMissingPower(now); err != nil {
		t.Fatal(err)
	}
	view := func() powerView {
		b, _ := admin.call(t, "GET /host-power?node=a", "", 200)
		var v powerView
		if json.Unmarshal(b, &v) != nil || strings.Contains(string(b), p.Permit) || strings.Contains(string(b), fp) {
			t.Fatal("leaked power secret")
		}
		return v
	}
	old := view()
	if old.Stage != "unknown" || len(old.History) != 1 || !old.Pending || old.Recovery == "" {
		t.Fatal(old)
	}
	admin.call(t, "POST /host-power", `{"action":"stop","node":"a"}`, 409)
	sample := spec.PowerReport{State: "eligible", Boot: p.Boot, Permit: p.Permit, Interface: "wan", Minimum: 900, Sample: now.Unix(), Receipt: id, Outcome: "failed"}
	send := func(peer string) {
		if e := s.db.Update(func(tx *sql.Tx) error {
			var reply spec.Reply
			err := s.powerExchange(tx, spec.Report{Power: &sample, Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PowerFeature}}}, &reply, peer, now, false, false)
			if reply.Power != nil {
				t.Fatal("unexpected retry")
			}
			return err
		}); e != nil {
			t.Fatal(e)
		}
	}
	send("different identity")
	if view().Stage != "unknown" {
		t.Fatal("forged identity")
	}
	send(fp)
	send(fp)
	if v := view(); v.Stage != "failed" || len(v.History) != 2 {
		t.Fatal(v)
	}
	sample.Boot = strings.Repeat("c", 64)
	send(fp)
	v := view()
	if v.Stage != "reconnected" || v.Enabled || v.Review != "" || !v.Pending {
		t.Fatal(v)
	}
	if guardHostOperation(s.db, "a") == nil {
		t.Fatal("address conflict ignored")
	}
	cmd := powerCommand{Node: "a", Action: "resolve", Review: old.Recovery, Confirm: "RECOVER a", Password: "testing-credential-2026"}
	post := func(want int) { raw, _ := json.Marshal(cmd); admin.call(t, "POST /host-power", string(raw), want) }
	post(409)
	cmd.Review = v.Recovery
	cmd.Confirm = "RECOVER ix"
	post(409)
	cmd.Confirm = "RECOVER a"
	post(200)
	x := view()
	if x.Stage != "resolved" || x.Enabled || x.Pending || x.Until != p.ClaimedUntil || len(x.History) != 4 {
		t.Fatal(x)
	}
	if guardHostOperation(s.db, "a") != nil {
		t.Fatal("unresolved conflict")
	}
	b, _ := admin.call(t, "GET /audit", "", 200)
	for _, stage := range []string{"power_unknown", "power_failed", "power_reconnected", "power_resolved"} {
		if !strings.Contains(string(b), stage) {
			t.Fatal("missing " + stage)
		}
	}
}
