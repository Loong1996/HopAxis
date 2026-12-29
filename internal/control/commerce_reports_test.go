package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCommerceReports(t *testing.T) {
	f := newSettlementSite(t)
	s := testConsole(t, f.Server)
	admin := s.login(t)
	s.call(t, "GET /commerce/overview", "", 401)
	admin.call(t, "GET /commerce/overview?days=400", "", 400)
	s.call(t, "GET /portal/history?type=ledger&account="+f.user, "", 401)
	w := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(w, f.user))
	s.cookie = w.Result().Cookies()[0]
	s.call(t, "GET /portal/history?type=ledger&account="+f.sponsor, "", 401)
	s.call(t, "GET /portal/history?type=ledger", "", 401)
	s.call(t, "GET /portal/history?type=ledger&account="+f.user+"&before=-2", "", 400)
	s.call(t, "GET /portal/history?type=unknown&account="+f.user, "", 400)
	day := time.Now().UTC().Format(time.DateOnly)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for i := range 54 {
			if err := commerceMove(tx, f.user, fmt.Sprintf("adjust/r%d", i), "adjust", fmt.Sprint(i), -1); err != nil {
				return err
			}
		}
		if err := commerceMove(tx, f.sponsor, "adjust/sponsor", "adjust", "other", 1); err != nil {
			return err
		}
		return saveBatch(tx, "a", spec.Batch{ID: identity.Random(), Usage: []spec.Usage{
			{Day: day, NodeID: "a", Role: "entry", ServiceID: "edge", ListenerID: "listener", RX: 10, TX: 200, Incomplete: true},
			{Day: day, NodeID: "a", Role: "host", RX: 3000, TX: 4000},
		}})
	}))
	body, _ := admin.call(t, "GET /commerce/overview?days=30", "", 200)
	var result reportSummary
	settlementCheck(t, json.Unmarshal(body, &result))
	if len(result.Days) != 30 || len(result.Top) != 1 || result.Top[0] != (rankedUsage{"edge", 10, 200, true}) {
		t.Fatal("entry ranking or day window", string(body))
	}
	var adjustment int64
	for _, v := range result.Movements {
		if v.Kind == "adjust" {
			adjustment += v.Cents
		}
	}
	if adjustment != -53 {
		t.Fatal("incorrect totals", string(body))
	}
	type page struct {
		Account, Next string
		Items         []struct{ Account, Note string }
	}
	load := func(w webClient, path string) page {
		t.Helper()
		raw, _ := w.call(t, "GET "+path, "", 200)
		var p page
		settlementCheck(t, json.Unmarshal(raw, &p))
		return p
	}
	q := "/portal/history?type=ledger&account=" + f.user
	first := load(s, q)
	if first.Account != f.user || len(first.Items) != 50 || first.Next == "" || first.Items[49].Note != "4" {
		t.Fatalf("page 1: %+v", first)
	}
	for _, v := range first.Items {
		if v.Account != f.user {
			t.Fatal("another account visible")
		}
	}
	f.adjust(t, f.user, -2)
	second := load(s, q+"&before="+first.Next)
	if len(second.Items) != 5 || second.Next != "" || second.Items[0].Note != "3" {
		t.Fatalf("unstable page 2: %+v", second)
	}
	a := load(admin, "/commerce/history?type=ledger&account="+f.sponsor)
	if len(a.Items) != 1 || a.Items[0].Note != "other" {
		t.Fatal(a)
	}
	settlementCheck(t, f.buy())
	orders := load(s, "/portal/history?type=orders&account="+f.user)
	if len(orders.Items) != 1 || orders.Items[0].Account != f.user {
		t.Fatal(orders)
	}
}
