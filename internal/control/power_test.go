package control

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPowerWarningsAndFreshness(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	peer := join(t, s, "a")
	fp := identity.Fingerprint(peer)
	base := time.Now().UTC().Truncate(time.Second)
	if base.Hour() == 23 && base.Minute() >= 50 {
		base = base.Add(-time.Hour)
	}
	day := base.Format(time.DateOnly)
	rule := dispatchRule{Node: "a", Interface: "wan", Version: 1, Enabled: true, QuotaBytes: 1000, Threshold: 90, Cycle: "daily", ResetDay: 1, Direction: "both"}
	config := noticeSettings{Enabled: true, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "telegram", Recipient: "100", Secret: "123:example_token_abcdef"}}}}
	if e := persist.Save(s.db, dispatchKey, map[string]dispatchPolicy{"a": {Rule: rule}}); e != nil {
		t.Fatal(e)
	}
	if e := persist.Save(s.db, "notifications", config); e != nil {
		t.Fatal(e)
	}
	if _, e := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Interfaces: []string{"wan"}, Drivers: []string{spec.PowerFeature}}}); e != nil {
		t.Fatal(e)
	}
	grant := spec.PowerReport{Boot: strings.Repeat("c", 64), Permit: strings.Repeat("a", 64), State: "eligible", Minimum: 800, Interface: "wan"}
	send := func(sec int64, bytes uint64, age int64) *spec.PowerChallenge {
		t.Helper()
		at := base.Add(time.Duration(sec) * time.Second)
		grant.Sample = at.Unix() - age
		r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PowerFeature}}, Power: &grant}
		if bytes > 0 {
			r.Batch = &spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{Day: day, NodeID: "a", Role: "host", ListenerID: "wan", TX: bytes}}}
		}
		var out spec.Reply
		if e := s.db.Update(func(tx *sql.Tx) error {
			if r.Batch != nil {
				if e := saveBatch(tx, "a", *r.Batch); e != nil {
					return e
				}
			}
			return s.powerExchange(tx, r, &out, fp, at, r.Batch != nil, false)
		}); e != nil {
			t.Fatal(e)
		}
		return out.Power
	}
	view := func(offset int64, enable bool) powerView {
		t.Helper()
		var v powerView
		if e := s.db.Update(func(tx *sql.Tx) error {
			at := base.Add(time.Duration(offset) * time.Second)
			var err error
			v, _, err = powerInspection(tx, "a", at)
			if err != nil || !enable {
				return err
			}
			return s.configurePower(tx, powerCommand{Node: "a", Action: "enable", Threshold: 950, Delay: 120, Confirm: "POWER OFF a", Review: v.Review}, at)
		}); e != nil {
			t.Fatal(v, e)
		}
		return v
	}
	send(0, 100, 0)
	if v := view(0, false); v.Enabled || v.Raw != 100 || v.Review == "" {
		t.Fatal(v)
	}
	view(0, true)
	send(5, 50, 30)
	if v := view(5, false); v.Enabled {
		t.Fatal("stale report left armed")
	}
	send(10, 1, 0)
	view(10, true)
	if e := s.db.Update(func(tx *sql.Tx) error { return powerCancel(tx, []string{"a"}, "artificial correction") }); e != nil {
		t.Fatal(e)
	}
	if v := view(10, false); v.Enabled {
		t.Fatal("manual change")
	}
	view(10, true)
	if send(15, 800, 0) != nil || view(15, false).Stage != "warning" {
		t.Fatal("warning missing")
	}
	if send(20, 10, 0) != nil || send(145, 10, 0) != nil {
		t.Fatal("early or no channel receipt")
	}
	b, e := powerLoad(s.db)
	if e != nil {
		t.Fatal(e)
	}
	delivered := noticeLedger{Channels: map[string]noticeState{"telegram": {Last: base.Add(140 * time.Second), Open: map[string]string{"power/a": powerWarningMessage("a", b["a"])}}}}
	if e := persist.Save(s.db, "notification-state", delivered); e != nil {
		t.Fatal(e)
	}
	if send(150, 10, 0) != nil {
		t.Fatal("summary-only ledger cannot authorize a power operation")
	}
	accepted := delivered.Channels["telegram"]
	accepted.PowerSent = map[string]int64{"power/a": base.Add(140 * time.Second).Unix()}
	delivered.Channels["telegram"] = accepted
	if err := persist.Save(s.db, "notification-state", delivered); err != nil {
		t.Fatal(err)
	}
	if send(259, 10, 0) != nil {
		t.Fatal("delay measured before actual warning acceptance")
	}
	ch := send(260, 10, 0)
	if ch == nil || ch.Execute {
		t.Fatal("no preliminary consent")
	}
	grant.Ready = ch.ID
	// The final confirmation cannot rely solely on the receipt read while preparing.
	var armed powerBook
	if err := persist.Load(s.db, powerBookKey, &armed); err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, "notification-state", noticeLedger{}); err != nil {
		t.Fatal(err)
	}
	if x := send(261, 0, 0); x != nil || view(261, false).Enabled {
		t.Fatal("stale channel proof remained valid")
	}
	if err := persist.Save(s.db, powerBookKey, armed); err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, "notification-state", delivered); err != nil {
		t.Fatal(err)
	}
	last := send(262, 0, 0)
	if last == nil || !last.Execute || last.ID != ch.ID {
		t.Fatal("no final handshake")
	}
	if send(263, 5, 0) != nil || view(263, false).Enabled {
		t.Fatal("duplicate")
	}
	grant.Boot = strings.Repeat("0", 64)
	send(264, 2, 0)
	if view(264, false).Review != "" {
		t.Fatal("reboot repeated same billing period")
	}
	t.Log("stale sample, manual cancellation, warning delivery, minimum wait, fresh recheck, idempotency and reboot passed; no system action")
}
