package control

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestMergeBusinessRollback(t *testing.T) {
	src, dst, raw, req, _, _ := prepareBusinessMerge(t)
	before, e := current(dst.db)
	settlementCheck(t, e)
	var originalBalance int
	settlementCheck(t, dst.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", dst.sponsor).Scan(&originalBalance))
	if originalBalance != 210 {
		t.Fatal("previous purchase commission missing", originalBalance)
	}
	commit, preview := reviewMerge(t, dst.admin, req, raw)
	owner := mappedMerge(t, preview, "account", src.user)
	// Fire *only* after the other business rows in this transaction are visible.
	// Dropping this trigger afterwards leaves the exact same merge request valid.
	_, e = dst.db.Exec(`CREATE TRIGGER qa_abort_merge BEFORE INSERT ON commerce_replies
   WHEN EXISTS(SELECT 1 FROM pay_orders WHERE state='paid')
   AND (SELECT COUNT(*) FROM commerce_accounts)=4
   AND EXISTS(SELECT 1 FROM commerce_subscriptions WHERE account=NEW.actor)
   AND EXISTS(SELECT 1 FROM commerce_ledger WHERE account=NEW.actor)
   BEGIN SELECT RAISE(ABORT,'controlled failure at incoming reply'); END`)
	settlementCheck(t, e)
	callMerge(t, dst.admin, "apply", commit, raw, 409)
	after, e := current(dst.db)
	settlementCheck(t, e)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("a failed import changed active inventory")
	}
	for _, query := range []string{
		"SELECT count(*) FROM pay_orders",
		"SELECT count(*) FROM commerce_tickets",
		"SELECT count(*) FROM commerce_replies",
		"SELECT count(*) FROM kv WHERE k LIKE 'merge/v1/%'",
		"SELECT count(*) FROM kv WHERE k LIKE 'ticket-file/v1/%'",
	} {
		dst.expect(t, 0, query)
	}
	dst.expect(t, 2, "SELECT count(*) FROM commerce_accounts")
	dst.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE account=?", owner)
	dst.expect(t, 1, "SELECT count(*) FROM commerce_orders")
	dst.alice.call(t, "GET /portal/state", "", 200)
	_, e = dst.db.Exec("DROP TRIGGER qa_abort_merge")
	settlementCheck(t, e)
	receipt := callMerge(t, dst.admin, "apply", commit, raw, 200)
	if receipt.Status != "applied" || receipt.Digest != preview.Digest {
		t.Fatal("valid retry lost")
	}
	dst.expect(t, 1, "SELECT count(*) FROM pay_orders")
	dst.expect(t, 1, "SELECT count(*) FROM commerce_replies WHERE actor=?", owner)
	dst.expect(t, 1, "SELECT count(*) FROM kv WHERE k LIKE 'ticket-file/v1/%'")
	t.Log("forced reply write error after payment, ledger and subscription inserts. All rolled back and a protected retry committed once")
	dst.adjust(t, dst.sponsor, 12)
	var latest MergeBackup
	settlementCheck(t, dst.withMergeBackup(t.Context(), func(_ *sql.Tx, v MergeBackup) error { latest = v; return nil }))
	root := dst.options.DataDir
	password, e := updateBackupKey(root)
	settlementCheck(t, e)
	check := func(snapshot MergeBackup, wantAccounts, wantBalance, wantPayments int) {
		t.Helper()
		dir := t.TempDir()
		settlementCheck(t, RestoreProtected(filepath.Join(root, "merge-backups", snapshot.Name), dir, password))
		db, e := mergeSQLite(filepath.Join(dir, "controller.db"), true)
		settlementCheck(t, e)
		defer db.Close()
		var accounts, cents, paid int
		settlementCheck(t, db.QueryRow("SELECT count(*) FROM commerce_accounts").Scan(&accounts))
		settlementCheck(t, db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", dst.sponsor).Scan(&cents))
		settlementCheck(t, db.QueryRow("SELECT count(*) FROM pay_orders").Scan(&paid))
		if accounts != wantAccounts || cents != wantBalance || paid != wantPayments {
			t.Fatalf("wrong point-in-time recovery %d / %d / %d", accounts, cents, paid)
		}
	}
	check(receipt.Backup, 2, originalBalance, 0)
	check(latest, 4, originalBalance+12, 1)
	dst.expect(t, int64(originalBalance+12), "SELECT cents FROM commerce_accounts WHERE id=?", dst.sponsor)
	t.Log("pre-merge and post-transaction copies restored separately. Later 12-fen ledger change remains in the new snapshot and live test target")
}

func TestMergeIncrementalAccounting(t *testing.T) {
	src, dst, raw, req, _, _ := prepareBusinessMerge(t)
	commit, plan := reviewMerge(t, dst.admin, req, raw)
	callMerge(t, dst.admin, "apply", commit, raw, 200)
	owner := mappedMerge(t, plan, "account", src.sponsor)
	srcLine, _, _ := src.sub(t)
	dstLine := mappedMerge(t, plan, "service", srcLine)
	src.adjust(t, src.sponsor, 17)
	_, e := src.db.Exec("UPDATE usage SET rx=rx+7,tx=tx+9 WHERE service=?", srcLine)
	settlementCheck(t, e)
	_, e = src.db.Exec("INSERT INTO usage VALUES(?,?,?,?,?,?,?,?)", "2026-12-21", "a", "entry", srcLine, "", 5, 12, 0)
	settlementCheck(t, e)
	latest, next := mergePlainInput(t, src.Server)
	approved, deltas := reviewMerge(t, dst.admin, next, latest)
	if deltas.Balances != "17" || deltas.RX != "12" || deltas.TX != "21" || len(deltas.Payments) != 0 || deltas.Commission != "0" || deltas.AttachmentBytes != 0 {
		t.Fatalf("latest snapshot was not accounted by difference, %+v", deltas)
	}
	dst.adjust(t, owner, 9)
	callMerge(t, dst.admin, "apply", approved, latest, 409)
	dst.expect(t, 213, "SELECT cents FROM commerce_accounts WHERE id=?", owner)
	dst.expect(t, 8192, "SELECT sum(rx) FROM usage WHERE service=?", dstLine)
	approved, deltas = reviewMerge(t, dst.admin, next, latest)
	if deltas.Balances != "17" {
		t.Fatal("local adjustment affected imported delta")
	}
	callMerge(t, dst.admin, "apply", approved, latest, 200)
	dst.expect(t, 230, "SELECT cents FROM commerce_accounts WHERE id=?", owner)
	dst.expect(t, 8204, "SELECT sum(rx) FROM usage WHERE service=?", dstLine)
	dst.expect(t, 4117, "SELECT sum(tx) FROM usage WHERE service=?", dstLine)
	dst.expect(t, 1, "SELECT count(*) FROM pay_orders")
	dst.expect(t, 1, "SELECT count(*) FROM commerce_replies")
	final, steady := reviewMerge(t, dst.admin, next, latest)
	if steady.Balances != "0" || steady.RX != "0" || steady.TX != "0" {
		t.Fatal("repeat counted deltas")
	}
	if r := callMerge(t, dst.admin, "apply", final, latest, 200); r.Status != "unchanged" {
		t.Fatal("repeat not idempotent")
	}
	t.Log("old empty-listener bucket isolated. Stale proof rejected. Local and source credits retained once")
}

func TestMergeExplicitIdentity(t *testing.T) {
	src := newDirectSite(t, true)
	dst := newDirectSite(t, true)
	const tag = "independent-test-subject"
	for _, f := range []*directSite{src, dst} {
		_, e := f.db.Exec("INSERT INTO external_links(provider,subject,account) VALUES(?,?,?)", "google", tag, f.sponsor)
		settlementCheck(t, e)
	}
	raw, req := mergePlainInput(t, src.Server)
	blocked := callMerge(t, dst.admin, "preview", req, raw, 200)
	if blocked.Status != "blocked" || strings.Contains(accessJSON(blocked), tag) {
		t.Fatal("exposed raw subject or skipped conflict")
	}
	var same, different *MergeConflict
	for i := range blocked.Problems {
		c := &blocked.Problems[i]
		if c.Kind != "account" {
			continue
		}
		if c.Source == src.sponsor {
			same = c
		}
		if c.Source == src.user {
			different = c
		}
	}
	if same == nil || different == nil || !slices.Contains(same.Options, "link") || slices.Contains(different.Options, "link") || same.Email != "sponsor@test.example" {
		t.Fatal("same email was treated like a provider identity, or a verified reference was unavailable")
	}
	decideIdentity(&req, blocked)
	for i := range req.Decisions {
		d := &req.Decisions[i]
		if d.Key == different.Key {
			d.Action, d.Target = "link", dst.user
		}
		if d.Key == same.Key {
			d.Action, d.Target = "link", dst.sponsor
		}
	}
	denial := callMerge(t, dst.admin, "preview", req, raw, 200)
	if denial.Status != "blocked" || denial.Preview != "" {
		t.Fatal("forged email-only identity approval")
	}
	for i := range req.Decisions {
		if req.Decisions[i].Key == different.Key {
			req.Decisions[i].Action, req.Decisions[i].Target = "omit", ""
		}
	}
	approved, plan := reviewMerge(t, dst.admin, req, raw)
	if referred := mappedMerge(t, plan, "account", src.sponsor); referred != dst.sponsor || plan.Balances != "200" {
		t.Fatal("verified match not used")
	}
	dst.bob.call(t, "GET /portal/state", "", 200)
	callMerge(t, dst.admin, "apply", approved, raw, 200)
	dst.bob.call(t, "GET /portal/state", "", 401)
	dst.alice.call(t, "GET /portal/state", "", 200)
	dst.expect(t, 2, "SELECT count(*) FROM commerce_accounts")
	dst.expect(t, 1, "SELECT count(*) FROM external_links")
	dst.expect(t, 400, "SELECT cents FROM commerce_accounts WHERE id=?", dst.sponsor)
	dst.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", dst.user)
	t.Log("a matched provider and subject still required a manual decision. Link revokes the selected sessions only")
}

func TestMergeDuplicateReceipt(t *testing.T) {
	src := newDirectSite(t, true)
	dst := newDirectSite(t, true)
	for _, f := range []*directSite{src, dst} {
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			if _, e := tx.Exec("INSERT INTO external_links(provider,subject,account) VALUES(?,?,?)", "google", "test-receipt-owner", f.sponsor); e != nil {
				return e
			}
			id := "HA" + identity.Hash(identity.Random())[:28]
			if _, e := tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,settled,transaction_id) VALUES(?,?,?,?,?,1,100,'paid',100,200,?)", id, f.sponsor, identity.Random(), "alipay", "synthetic-same-merchant", "independent-proof-1"); e != nil {
				return e
			}
			return commerceCredit(tx, f.sponsor, "alipay", id, "CNY", 100)
		}))
	}
	raw, req := mergePlainInput(t, src.Server)
	var plan MergeReport
	states := map[string]bool{}
	for range 5 {
		plan = callMerge(t, dst.admin, "preview", req, raw, 200)
		if plan.Status == "review" {
			break
		}
		for _, issue := range plan.Problems {
			if issue.Resolved {
				continue
			}
			decision := MergeDecision{Key: issue.Key, Reason: "Fixture merchant and owner independently confirmed"}
			switch issue.Kind {
			case "payment-owner":
				decision.Action = "verify"
			case "account":
				if issue.Source == src.user {
					decision.Action = "omit"
				} else {
					decision.Action = "link"
					decision.Target = dst.sponsor
				}
			case "payment", "node":
				decision.Action, decision.Target = "reuse", issue.Target
			default:
				t.Fatal("unexpected conflict", issue.Kind)
			}
			states[issue.Kind] = true
			req.Decisions = append(req.Decisions, decision)
		}
	}
	if plan.Status != "review" || !states["payment-owner"] || !states["payment"] || !states["account"] || plan.Balances != "200" || len(plan.Payments) != 0 || plan.Counts["payment"].Reused != 1 {
		t.Fatal("wrong duplicate projection", plan.Status, plan.Balances, plan.Payments, states)
	}
	req.Preview, req.Confirm = plan.Preview, plan.Digest
	callMerge(t, dst.admin, "apply", req, raw, 200)
	dst.expect(t, 1, "SELECT count(*) FROM pay_orders")
	dst.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='payment' AND account=?", dst.sponsor)
	dst.expect(t, 500, "SELECT cents FROM commerce_accounts WHERE id=?", dst.sponsor)
	// A fresh merge must allow the operator to omit the unrelated buyer
	// again, without silently reviving an earlier affirmative identity link.
	next := MergeRequest{Format: "backup", Plain: true, SHA256: req.SHA256, Fingerprint: req.Fingerprint}
	repeated := callMerge(t, dst.admin, "preview", next, raw, 200)
	for _, issue := range repeated.Problems {
		if !issue.Resolved {
			if issue.Kind != "account" || issue.Source != src.user {
				t.Fatal(issue.Kind)
			}
			next.Decisions = append(next.Decisions, MergeDecision{Key: issue.Key, Reason: "No separate owner approval", Action: "omit"})
		}
	}
	again, verify := reviewMerge(t, dst.admin, next, raw)
	if verify.Balances != "0" || len(verify.Payments) != 0 {
		t.Fatal("counted merged money again")
	}
	callMerge(t, dst.admin, "apply", again, raw, 200)
	dst.expect(t, 500, "SELECT cents FROM commerce_accounts WHERE id=?", dst.sponsor)
	dst.expect(t, 1, "SELECT count(*) FROM pay_orders")
	t.Log("identity, merchant and ledger reviewed separately. Source + target credits 200+200, duplicated receipt credited only once at 100")
}

func TestMergeCorruptFinancialAndFileRejected(t *testing.T) {
	src, dst, _, _, _, ticket := prepareBusinessMerge(t)
	var meta ticketMeta
	settlementCheck(t, persist.Load(src.db, "ticket/v1/"+ticket, &meta))
	if len(meta.Files) != 1 {
		t.Fatal("expected one file in fixture")
	}
	key := "ticket-file/v1/" + ticket + "/" + meta.Files[0].ID
	var saved []byte
	settlementCheck(t, persist.Load(src.db, key, &saved))
	settlementCheck(t, persist.Save(src.db, key, []byte("wrong attachment")))
	assertBlocked := func(want int) {
		t.Helper()
		raw, req := mergePlainInput(t, src.Server)
		result := callMerge(t, dst.admin, "preview", req, raw, 200)
		decideIdentity(&req, result)
		callMerge(t, dst.admin, "preview", req, raw, want)
		dst.expect(t, 2, "SELECT count(*) FROM commerce_accounts")
		dst.expect(t, 0, "SELECT count(*) FROM pay_orders")
		dst.expect(t, 0, "SELECT count(*) FROM kv WHERE k LIKE 'merge/v1/%'")
	}
	assertBlocked(422)
	settlementCheck(t, persist.Save(src.db, key, saved))
	_, e := src.db.Exec("UPDATE pay_orders SET account=? WHERE state='paid'", src.sponsor)
	settlementCheck(t, e)
	assertBlocked(409)
}
