package control

import (
	"bytes"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Two signed direct deliveries including a discounted renewal, three more
// collection currencies, a redeemed credit, a commission reversal and a
// target balance purchase. Each event has a distinct accounting scope.
func TestMergeReceiptBook(t *testing.T) {
	export := os.Getenv("HOPAXIS_STATEMENT_EVIDENCE") == "1"
	src := billingFixture(t)
	issue := func(kind string, n int64) string {
		raw := inventoryPost(t, src.admin, "/commerce/action", commerceCommand{Action: "issue", Code: commerceCode{Kind: kind, Amount: n, Remaining: 1, Expires: time.Now().Unix() + 3600}}, 200)
		return accessRead[map[string]string](t, raw)["code"]
	}
	credit := issue("credit", 7)
	redeem := voucherRedeem(src.user, credit)
	inventoryPost(t, src.alice, "/portal/action", redeem, 200)
	inventoryPost(t, src.alice, "/portal/action", redeem, 200)
	discount := issue("discount", 1000)
	svc, expiry, version := src.sub(t)
	id := src.order(t, src.alice, src.quote(t, src.alice, src.user, version, discount))
	for range 2 {
		src.approve(t, id, "qa-repeat-renewal-payment", 100)
	}
	src.finish(t)
	if renewed, until, _ := src.sub(t); renewed != svc || until <= expiry {
		t.Fatal("renewal not delivered to the same service")
	}
	src.wallet(t, 21, 0, 0)
	reverse := commissionCmd("reverse")
	reverse.ID, reverse.Revision, reverse.Reason = src.metadata(t, id).Business.Order, 1, "independent synthetic correction"
	for range 2 {
		inventoryPost(t, src.admin, adminCommission, reverse, 200)
	}
	src.wallet(t, 11, 0, 0)
	when := time.Now().UTC().Truncate(24 * time.Hour)
	from, e := current(src.db)
	settlementCheck(t, e)
	route := from.Plan.Routes[0]
	settlementCheck(t, src.db.Update(func(tx *sql.Tx) error {
		for i := range 3 {
			if e := commerceCredit(tx, src.user, "test-provider", "0000000000000000000000000000358"+fmt.Sprint(i), "CNY", 100); e != nil {
				return e
			}
		}
		if _, e := tx.Exec("UPDATE pay_orders SET created=?,settled=?", when.Unix()+1, when.Unix()+2); e != nil {
			return e
		}
		for _, row := range []spec.Usage{
			{NodeID: route.Entry, Role: "entry", ServiceID: route.ServiceID, ListenerID: route.ListenerIDs[0], RX: 6000, TX: 8000},
			{NodeID: "ix", Role: "transit", ServiceID: route.ServiceID, ListenerID: "redundant", RX: 6000, TX: 8000},
			{NodeID: route.Entry, Role: "host", ListenerID: "eth0", RX: 121234, TX: 456789},
		} {
			if _, e := tx.Exec("INSERT INTO usage VALUES(?,?,?,?,?,?,?,?)", when.Format(time.DateOnly), row.NodeID, row.Role, row.ServiceID, row.ListenerID, row.RX, row.TX, 0); e != nil {
				return e
			}
		}
		return nil
	}))
	rule := dispatchRule{Node: route.Entry, Cycle: "daily", Direction: "both", Enabled: true, QuotaBytes: 1 << 30, Threshold: 90, ResetDay: 1}
	inventoryPost(t, src.admin, "/dispatch-quota", rule, 200)
	correction := map[string]any{"node": route.Entry, "start": when.Format(time.DateOnly), "version": 1, "raw": 578023, "correct": 452200, "reason": "check against isolated invoice", "key": "merge-confirm-0001", "confirm": true}
	for range 2 {
		inventoryPost(t, src.admin, "/dispatch-quota/correct", correction, 200)
	}
	currentReports, _ := src.admin.call(t, "GET /dispatch-quota", "", 200)
	if rows := accessRead[[]dispatchReport](t, currentReports); !slices.ContainsFunc(rows, func(row dispatchReport) bool {
		return row.Node == route.Entry && row.Raw == 578023 && row.Used == 452200
	}) {
		t.Fatal("local correction failed")
	}
	dst := newDirectSite(t, true)
	if export {
		t.Setenv("HOPAXIS_STATEMENT_EVIDENCE", "1")
	}
	dst.offer(t, "active", 2)
	inventoryPost(t, dst.alice, "/portal/action", inventoryPurchase(dst.user, dst.plan, "0"), 200)
	dst.finish(t)
	raw, req := mergePlainInput(t, src.Server)
	want := map[string]string{"CNY": "2.10", "USD": "1.01", "JPY": "101", "USDT": "1.123456789012345678"}
	approved, preview := reviewMerge(t, dst.admin, req, raw)
	if !maps.Equal(preview.Payments, want) {
		t.Fatal("wrong projected receipts", preview.Payments)
	}
	if warnings, e := mergeRollbackWarnings(dst.db); e != nil || len(warnings) != 0 {
		t.Fatal("preview introduced an upgrade block", warnings, e)
	}
	first := callMerge(t, dst.admin, "apply", approved, raw, 200)
	if warnings, e := mergeRollbackWarnings(dst.db); e != nil || len(warnings) != 1 || !strings.Contains(warnings[0], first.Backup.Name) {
		t.Fatal("no recovery guidance", warnings, e)
	}
	buyer := mappedMerge(t, first, "account", src.user)
	sid := mappedMerge(t, first, "service", route.ServiceID)
	scope := mappedMerge(t, first, "template", "tpl")
	dst.expect(t, commerceMaxCents-22, "SELECT cents FROM commerce_accounts WHERE id=?", buyer)
	dst.expect(t, commerceMaxCents-22, "SELECT SUM(delta) FROM commerce_ledger WHERE account=?", buyer)
	dst.expect(t, 0, "SELECT count(*) FROM commerce_codes")
	if first.Commission != "11" {
		t.Fatal("commission reversal missing", first.Commission)
	}
	if rules, e := loadDispatch(dst.db); e != nil || len(rules) != 0 {
		t.Fatal("foreign dispatch was activated", e)
	}
	dst.expect(t, 0, "SELECT count(*) FROM usage WHERE role='host' AND node=?", route.Entry)
	dst.expect(t, 1, "SELECT count(*) FROM usage WHERE role='host' AND node=?", mappedMerge(t, first, "history-host", route.Entry))
	reconcile := func() {
		t.Helper()
		req, book := statementPreview(t, dst.admin, adminStatement, statementQuery{statementFilter: statementFilter{Type: "all"}})
		totals := map[string]string{}
		for _, v := range book.Totals {
			if v.Type == "receipts" {
				totals[v.Currency] = v.Amount
			}
		}
		if !maps.Equal(totals, want) || book.Count["payments"] != 5 || book.Count["orders"] != 3 || book.Count["commissions"] != 3 {
			t.Fatal("C16 statement discrepancy", book.Count, totals)
		}
		x := statementArchive(t, dst.admin, adminStatement, req)
		for _, part := range x {
			if bytes.Contains(part, []byte(credit)) || bytes.Contains(part, []byte(discount)) {
				t.Fatal("voucher secret leaked")
			}
		}
		if !bytes.Contains(x["xl/worksheets/sheet2.xml"], []byte(want["USDT"])) || !bytes.Contains(x["xl/worksheets/sheet4.xml"], []byte(buyer)) {
			t.Fatal("xlsx omitted precise receipt or owner")
		}
		settlementCheck(t, dst.db.Update(func(tx *sql.Tx) error {
			daily, e := dst.opsSummary(tx, when, nil)
			if e != nil {
				return e
			}
			if !maps.Equal(daily.Amounts, want) || daily.Traffic.Total != 14000 || daily.Traffic.Missing || len(daily.Customers) != 1 || len(daily.Rules) != 1 || daily.Customers[0].Value != 14000 || daily.Rules[0].Value != 14000 {
				t.Fatal("B11 daily totals or entry ranking mismatch", daily)
			}
			cur, e := current(tx)
			if e != nil {
				return e
			}
			for _, kind := range []string{"template", "service"} {
				id := scope
				if kind == "service" {
					id = sid
				}
				summary, e := logicalUsage(tx, cur, kind, id, daily.Day, daily.Day, true, nil, 0)
				if e != nil {
					return e
				}
				if summary.Total != 14000 || summary.Rules != 1 || summary.Rows[0].ID != sid {
					t.Fatal("historical group attribution missing", summary)
				}
			}
			return nil
		}))
	}
	reconcile()
	second, again := reviewMerge(t, dst.admin, req, raw)
	if len(again.Payments) != 0 || again.RX != "0" || again.TX != "0" {
		t.Fatal("repeated progress counted")
	}
	if result := callMerge(t, dst.admin, "apply", second, raw, 200); result.Status != "unchanged" {
		t.Fatal("second commit wrote records")
	}
	reconcile()
	if warnings, e := mergeRollbackWarnings(dst.db); e != nil || len(warnings) != 1 || !strings.Contains(warnings[0], first.Backup.Name) {
		t.Fatal("original rollback reference was replaced")
	}
	t.Log("D03 ledger + C16 XLSX + B11 agree across repeat. Renewal 90+10 fen, redeemed 7, commissions 11+10-10. Host 578023 corrected to 452200 without changing 14000 entry bytes")
}

func TestMergeSelfLease(t *testing.T) {
	src, _ := productSite(t)
	dst, _ := productSite(t)
	srcEnt, _ := productPurchase(t, src, src.user, src.alice)
	old := productCreate(t, src, srcEnt, 21000)
	dstEnt, _ := productPurchase(t, dst, dst.user, dst.alice)
	activeID := productCreate(t, dst, dstEnt, 21000)
	before, original := selfCurrent(t, dst)
	raw, req := mergePlainInput(t, src.Server)
	type snapshotCheck struct {
		Req  MergeRequest
		View MergeReport
	}
	var chosen snapshotCheck
	for range 4 {
		report := callMerge(t, dst.admin, "preview", req, raw, 200)
		if report.Status == "review" {
			req.Confirm, req.Preview = report.Digest, report.Preview
			chosen = snapshotCheck{req, report}
			break
		}
		for _, issue := range report.Problems {
			if issue.Kind == "port" && !issue.Resolved {
				req.Decisions = append(req.Decisions, MergeDecision{Key: issue.Key, Action: "move", Target: "21002", Reason: "Separate from the active lease"})
				issue.Resolved = true
			} else if !issue.Resolved {
				decideIdentity(&req, MergeReport{Problems: []MergeConflict{issue}})
			}
		}
	}
	if chosen.View.Status != "review" || chosen.View.Counts["reserved"].Held != 1 {
		t.Fatal("missing isolated reservation", chosen.View.Problems)
	}
	result := callMerge(t, dst.admin, "apply", chosen.Req, raw, 200)
	user := mappedMerge(t, result, "account", src.user)
	id := mappedMerge(t, result, "service", old)
	grant := mappedMerge(t, result, "self-grant", src.user+"/"+srcEnt)
	after, local := selfCurrent(t, dst)
	if !reflect.DeepEqual(before.Plan.Listeners, after.Plan.Listeners) || !reflect.DeepEqual(before.Plan.SelfHolds, after.Plan.SelfHolds) || !reflect.DeepEqual(original, local) || !local.Owned[activeID] {
		t.Fatal("local reservation or active rule changed")
	}
	rec, e := selfLoad(dst.db, user)
	settlementCheck(t, e)
	lease := rec.Sources[grant]
	if !rec.Owned[id] || rec.History[id] != grant || lease.Grant.Enabled || !lease.Suspended || lease.ReservedFirst != 0 || lease.ReservedLast != 0 || lease.usable(after.Catalog) || !strings.HasPrefix(grant, "sg-") {
		t.Fatal("import opened a self-service grant")
	}
	if !slices.ContainsFunc(after.Catalog.Services, func(v spec.Service) bool {
		return v.ID == id && v.Disabled && v.Port == 21002 && rec.owns(user, v) && selfSourceID(v) == grant && slices.Contains(v.Self.Stops, "grant")
	}) {
		t.Fatal("wrong self ownership, permission or conflict port")
	}
	dst.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE account=? AND service=?", user, grant)
	next, _ := reviewMerge(t, dst.admin, MergeRequest{Format: "backup", Fingerprint: src.fingerprint, Plain: true, SHA256: req.SHA256}, raw)
	if again := callMerge(t, dst.admin, "apply", next, raw, 200); again.Status != "unchanged" {
		t.Fatal("self-service repeat not stable")
	}
	t.Log("both sites had active self-service leases. Existing holds preserved, imported rights suspended and rule parked on a separate reviewed port")
}
