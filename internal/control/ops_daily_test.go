package control

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHostCostEndOfMonthAndRetry(t *testing.T) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	now := time.Date(2028, 1, 29, 1, 5, 0, 0, time.UTC)
	apply := func(req opsRequest) opsHost {
		t.Helper()
		req.Confirm = true
		req.Catalog = 1
		var out opsHost
		if e := s.db.Update(func(tx *sql.Tx) error { var e error; out, e = opsHostChange(tx, req, now); return e }); e != nil {
			t.Fatal(e)
		}
		return out
	}
	b := hostBill{Provider: "vendor", Cost: 5000, Currency: "CNY", Due: "2028-01-31T10:30", Cycle: "monthly", Zone: "Asia/Shanghai", Renewal: true, Warn: 5}
	a := apply(opsRequest{Action: "save", ID: "a", Bill: b})
	if nextOpsDue(a) != "2028-02-29T10:30" || opsBillStatus(b, now) != "soon" {
		t.Fatal("month end")
	}
	base := noticeSettings{Enabled: true, Threshold: 90, Channels: []noticeChannel{{true, notify.Target{Kind: "telegram", Recipient: "7", Secret: "123:example_token_abcdef"}}}}
	st := spec.State{Catalog: c, Revision: 1, Nodes: []spec.NodeStatus{{ID: "a", Enrolled: true, Online: false, LastSeen: &now}}}
	calls := 0
	issue := func(when time.Time) {
		t.Helper()
		book, e := loadHostBook(s.db)
		if e != nil {
			t.Fatal(e)
		}
		next := noticeCondition(base, st, when)
		opsBillConditions(book, st, nil, when, next)
		if e = s.deliverNotices(t.Context(), base, st, when, next, func(_ context.Context, to notify.Target, msg string) error {
			calls++
			if to.Recipient != "7" || !strings.Contains(msg, "vendor") || strings.Contains(msg, "离线") {
				t.Fatal("recipient or suppression", msg)
			}
			if calls == 1 {
				return errors.New("test channel unavailable")
			}
			return nil
		}); e != nil {
			t.Fatal(e)
		}
	}
	issue(now)
	issue(now.Add(time.Minute))
	issue(now.Add(6 * time.Minute))
	issue(now.Add(12 * time.Minute))
	if calls != 2 {
		t.Fatal("unexpected billing retry", calls)
	}
	req := opsRequest{Action: "renew", ID: "a", Version: 1, Due: nextOpsDue(a), Key: "test-renewal-1"}
	if nextOpsDue(apply(req)) != "2028-03-31T10:30" || apply(req).Version != 2 {
		t.Fatal("lost anchor or double settlement")
	}
	req = opsRequest{Action: "extend", ID: "a", Version: 2, Due: "2029-01-02T10:30", Key: "test-extend-2"}
	apply(req)
	var h []opsRenewal
	if e := persist.Load(s.db, opsHistoryKey("a"), &h); e != nil || len(h) != 2 || h[0].Cost != 5000 || h[1].Cost != 0 {
		t.Fatal(h, e)
	}
	issue(now.Add(13 * time.Minute))
	if calls != 2 {
		t.Fatal("stale reminder")
	}
	b.Currency = "USD"
	b.MutedUntil = now.AddDate(1, 0, 0).Unix()
	apply(opsRequest{Action: "save", ID: "ix", Bill: b})
	book, e := loadHostBook(s.db)
	if e != nil {
		t.Fatal(e)
	}
	totals := opsCostTotals(book)
	if len(totals) != 2 || totals["USD"]["monthly"] != 5000 || totals["CNY"]["monthly"] != 5000 {
		t.Fatal(totals)
	}
	if _, e := opsDue("2027-03-14T02:35", "America/New_York"); e == nil {
		t.Fatal("accepted nonexistent clock time")
	}
	if opsBillStatus(b, now.AddDate(1, 0, 0)) != "expired" {
		t.Fatal("expiry")
	}
}

func TestOpsReportDaily(t *testing.T) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	start := time.Date(2028, 1, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1)
	now := end.Add(time.Hour)
	schedule := opsSchedule{Enabled: true, Zone: "Asia/Shanghai", Activated: start.Unix(), Recipients: []opsRecipient{{"one", "telegram", "111"}, {"two", "telegram", "222"}}, Hour: 1}
	base := noticeSettings{Enabled: true, Channels: []noticeChannel{{true, notify.Target{Kind: "telegram", Recipient: "7", Secret: "123:example_token_abcdef"}}}}
	links := map[string]logicalLink{"aaa": {Node: "a", Owner: "alice", Service: "rule"}, "bbb": {Node: "ix", Owner: "alice", Service: "rule"}}
	if e := persist.Save(s.db, logicalLinksKey, links); e != nil {
		t.Fatal(e)
	}
	add := func(id, l, b string, when time.Time, n uint64) {
		t.Helper()
		if e := s.db.Update(func(tx *sql.Tx) error {
			v := spec.Usage{NodeID: id, ListenerID: l, ServiceID: "rule", Day: when.UTC().Format(time.DateOnly), Role: "entry", TX: n}
			other := v
			other.Role = "transit"
			other.TX = 100000
			return saveBatch(tx, id, spec.Batch{ID: b, Usage: []spec.Usage{v, other}})
		}); e != nil {
			t.Fatal(e)
		}
	}
	mark := func(at time.Time, online bool) {
		t.Helper()
		if e := s.db.Update(func(tx *sql.Tx) error {
			return recordOpsTime(tx, schedule, []spec.NodeStatus{{ID: "a", Enrolled: true, Online: online, LastSeen: &start}}, at)
		}); e != nil {
			t.Fatal(e)
		}
	}
	add("a", "aaa", "previous-day", start.Add(-time.Minute), 200)
	mark(start, false)
	mark(start.Add(30*time.Second), false)
	mark(start.Add(time.Minute), true)
	add("a", "aaa", "early-entry", start.Add(time.Hour), 2000)
	add("a", "aaa", "early-entry", start.Add(time.Hour), 2000)
	add("ix", "bbb", "other-node", end.Add(-time.Hour), 3000)
	mark(end, true)
	add("ix", "bbb", "next-day", end.Add(time.Minute), 1000)
	if e := s.db.Update(func(tx *sql.Tx) error {
		r, e := s.opsSummary(tx, start, []spec.NodeStatus{{Online: true}, {}})
		if e != nil {
			return e
		}
		if r.Online != 1 || r.Hosts != 2 || r.Traffic.Total != 5000 || r.Traffic.Missing || len(r.Customers) != 1 || len(r.Rules) != 1 || r.Rules[0].Value != 5000 || r.Offline[0].Value != 60 || r.Observed != 60 || strings.Contains(r.message(), "alice") {
			t.Fatal(r)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	schedule.Activated = end.Unix()
	sent := map[string]int{}
	send := func(_ context.Context, d notify.Target, msg string) error {
		sent[d.Recipient]++
		if d.Recipient == "222" && sent["222"] == 1 {
			return errors.New("offline fixture")
		}
		return nil
	}
	for _, offset := range []int{-1, 0, 1, 6, 7} {
		if e := s.runOpsDaily(t.Context(), base, schedule, spec.State{Catalog: c}, now.Add(time.Duration(offset)*time.Minute), send); e != nil {
			t.Fatal(e)
		}
	}
	if sent["111"] != 1 || sent["222"] != 2 {
		t.Fatal("per recipient replay", sent)
	}
	if dates := opsReportDays(now.AddDate(0, 0, 2), schedule, loc); len(dates) != 3 {
		t.Fatal("missed days")
	}
	t.Log("non-UTC exact day = 2000 + 3000 B, transit, duplicate and adjacent days excluded; 60s offline; only failed receiver retried")
}
