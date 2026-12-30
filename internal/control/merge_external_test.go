package control

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// No inherited DSN is used in ordinary test runs. The companion script
// provisions three disposable primaries inside its private network namespace.
func TestMergeExternalPrimary(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "MergeExternalPrimary" || os.Getenv("HOPAXIS_MERGE_ISOLATED") != "1" {
		t.Skip("requires scripts/test_merge_external.sh")
	}
	src, dst, recovery := os.Getenv("HOPAXIS_DB_DSN_FILE"), os.Getenv("TEST_MERGE_DSN"), os.Getenv("TEST_MERGE_RECOVERY")
	for _, path := range []string{src, dst, recovery} {
		if !strings.HasPrefix(path, "/tmp/merge-") {
			t.Fatal("not an isolated primary")
		}
	}
	if src == dst || src == recovery || dst == recovery {
		t.Fatal("one primary per role required")
	}
	fresh := func(path string) *inventorySite {
		t.Setenv("HOPAXIS_DB_DSN_FILE", path)
		f := inventoryFromSite(t, newSettlementSite(t))
		f.offer(t, "active", 3)
		inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
		productAck(t, f)
		settlementCheck(t, f.commerceReconcile())
		inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Tickets: true}}, 200)
		inventoryPost(t, f.admin, "/commerce/tickets", ticketCommand{Action: "attachments", Enabled: new(true)}, 200)
		create := ticketCommand{Account: f.user, Category: "billing", Priority: "normal", Key: identity.Random(), Action: "create", Subject: "Private test", Text: "Isolated merge", File: &ticketUpload{Name: "local.txt", Data: []byte("merge evidence")}}
		inventoryPost(t, f.alice, "/portal/tickets", create, 200)
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			now := time.Now().Unix()
			id := "HA" + identity.Hash(identity.Random())[:28]
			if _, e := tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created) VALUES(?,?,?,?,?,?,?,'creating',?)", id, f.user, identity.Random(), "alipay", "qa-merchant", true, 100, now); e != nil {
				return e
			}
			if _, e := tx.Exec("UPDATE pay_orders SET state=?,settled=?,transaction_id=?,checkout='',qr='' WHERE id=?", "paid", now, identity.Random(), id); e != nil {
				return e
			}
			if e := commerceCredit(tx, f.user, "alipay", id, "CNY", 100); e != nil {
				return e
			}
			return nil
		}))
		return f
	}
	source := fresh(src)
	pass := identity.Random() + identity.Random()
	file, e := os.CreateTemp(t.TempDir(), "snapshot-*")
	settlementCheck(t, e)
	settlementCheck(t, source.writeExternalBackup(t.Context(), file, pass))
	settlementCheck(t, file.Close())
	raw, e := os.ReadFile(file.Name())
	settlementCheck(t, e)
	input := MergeRequest{Format: "backup", Passphrase: pass, Fingerprint: source.fingerprint}
	target := fresh(dst)
	query, summary := reviewMerge(t, target.admin, input, raw)
	if !summary.Origin.Encrypted || summary.Origin.Driver != os.Getenv("HOPAXIS_DB_DRIVER") || summary.Payments["CNY"] != "1.00" {
		t.Fatal("unverified external origin or incorrect income")
	}
	first := callMerge(t, target.admin, "apply", query, raw, 200)
	if first.Status != "applied" {
		t.Fatal("no external commit")
	}
	again, _ := reviewMerge(t, target.admin, input, raw)
	if second := callMerge(t, target.admin, "apply", again, raw, 200); second.Status != "unchanged" {
		t.Fatal("repeated import")
	}
	f := statementQuery{statementFilter: statementFilter{Type: "all"}}
	request, book := statementPreview(t, target.admin, adminStatement, f)
	if book.Count["payments"] != 2 || book.Count["orders"] != 2 {
		t.Fatal("external statement did not match ledger", book.Count)
	}
	statementArchive(t, target.admin, adminStatement, request)
	target.expect(t, 4, "SELECT count(*) FROM commerce_accounts")
	target.expect(t, 2, "SELECT count(*) FROM commerce_orders")
	before, e := os.Open(filepath.Join(target.options.DataDir, "merge-backups", first.Backup.Name))
	settlementCheck(t, e)
	defer before.Close()
	secret, e := updateBackupKey(target.options.DataDir)
	settlementCheck(t, e)
	t.Setenv("HOPAXIS_DB_DSN_FILE", recovery)
	restore, e := PrepareExternalTarget(t.Context())
	settlementCheck(t, e)
	dir := t.TempDir()
	_, e = RestoreExternalBackup(t.Context(), restore, before, secret, dir, target.Fingerprint(), "", "", summary.Revision)
	settlementCheck(t, e)
	settlementCheck(t, restore.Close())
	original, e := persist.Open(dir, "controller", schema+observeSchema+moduleSchema())
	settlementCheck(t, e)
	defer original.Close()
	var accounts int
	settlementCheck(t, original.QueryRow("SELECT count(*) FROM commerce_accounts").Scan(&accounts))
	if accounts != 2 {
		t.Fatal("recovery did not restore original account count")
	}
	if bytes.Contains(raw, []byte("qa-merchant")) {
		t.Fatal("cleartext archive")
	}
	t.Logf("%s encrypted source, live-primary preflight, commit, deduplication, XLSX and restoration into a third clean database passed", first.Backup.Driver)
}
