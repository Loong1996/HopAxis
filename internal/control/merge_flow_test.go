package control

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func callMerge(t *testing.T, c webClient, action string, request MergeRequest, data []byte, status int) MergeReport {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	settlementCheck(t, w.WriteField("manifest", accessJSON(request)))
	part, e := w.CreateFormFile("source", "controller.db")
	settlementCheck(t, e)
	_, e = part.Write(data)
	settlementCheck(t, e)
	settlementCheck(t, w.Close())
	output, _ := c.call(t, "POST /merge/"+action, b.String(), status, func(r *http.Request) { r.Header.Set("Content-Type", w.FormDataContentType()) })
	if status != 200 {
		return MergeReport{}
	}
	return accessRead[MergeReport](t, output)
}
func decideIdentity(in *MergeRequest, report MergeReport) {
	for _, c := range report.Problems {
		if c.Resolved {
			continue
		}
		decision := MergeDecision{Key: c.Key, Reason: "Verified isolated QA migration"}
		switch c.Kind {
		case "node":
			decision.Action = "reuse"
			decision.Target = c.Target
		case "account":
			decision.Action = "separate"
			decision.Target = "imported-" + strings.ToLower(c.Source) + "@example.test"
		case "port":
			decision.Action = "move"
			decision.Target = "21001"
		case "pending-payout", "pending-commission", "pending-withdrawal":
			decision.Action = "hold"
		default:
			continue
		}
		in.Decisions = append(in.Decisions, decision)
	}
}
func reviewMerge(t *testing.T, client webClient, in MergeRequest, payload []byte) (MergeRequest, MergeReport) {
	t.Helper()
	for range 4 {
		review := callMerge(t, client, "preview", in, payload, 200)
		if review.Status == "review" {
			if review.Preview == "" || len(review.Digest) != 64 {
				t.Fatal("unsigned review")
			}
			in.Confirm, in.Preview = review.Digest, review.Preview
			return in, review
		}
		before := len(in.Decisions)
		decideIdentity(&in, review)
		if before == len(in.Decisions) {
			t.Fatalf("unresolved %+v", review.Problems)
		}
	}
	t.Fatal("missing review")
	return in, MergeReport{}
}
func mappedMerge(t *testing.T, r MergeReport, kind, old string) string {
	t.Helper()
	for _, v := range r.Mapping {
		if v.From == old && v.Kind == kind && v.To != "" {
			return v.To
		}
	}
	t.Fatalf("missing mapped %s", kind)
	return ""
}
func prepareBusinessMerge(t *testing.T) (*directSite, *directSite, []byte, MergeRequest, string, string) {
	t.Helper()
	source := newCommissionSite(t)
	source.commissionPolicy(t, "repeat", 0, 1)
	pay := source.buyOnline(t)
	id, _, _ := source.sub(t)
	wallet := source.wallet(t, 11, 0, 0)
	transfer := commissionCmd("transfer")
	transfer.Amount, transfer.Account, transfer.Revision = 4, source.sponsor, wallet.Sequence
	inventoryPost(t, source.bob, portalCommission, transfer, 200)
	inventoryPost(t, source.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Tickets: true}}, 200)
	inventoryPost(t, source.admin, "/commerce/tickets", ticketCommand{Action: "attachments", Enabled: new(true)}, 200)
	create := newTicketCommand(source)
	create.Plan = source.plan
	create.File = &ticketUpload{Name: "receipt.txt", Data: []byte("synthetic local receipt")}
	created := accessRead[map[string]string](t, inventoryPost(t, source.alice, "/portal/tickets", create, 200))
	_, e := source.db.Exec("INSERT INTO usage VALUES(?,?,?,?,?,?,?,?)", "2026-12-21", "a", "entry", id, "local-history", 8192, 4096, 0)
	settlementCheck(t, e)
	_, e = source.db.Exec("INSERT INTO observe_schedule VALUES(?,?,?,?,?,?,?)", id, "a", "tcping", "old-signature", 5, 0, "")
	settlementCheck(t, e)
	_, e = source.db.Exec("INSERT INTO external_links(provider,subject,account) VALUES(?,?,?)", "google", "private-provider-key", source.user)
	settlementCheck(t, e)
	settlementCheck(t, persist.Save(source.db, "bots/delivery-v1", []botLetter{{Key: "blocked", Text: "private-bot-message"}}))
	settlementCheck(t, persist.Save(source.db, "assistant/draft-test", "private-agent-action"))
	settlementCheck(t, persist.Save(source.db, "website/test", "private-website"))
	settlementCheck(t, persist.Save(source.db, "portal-session-test", "private-session"))
	settlementCheck(t, persist.Save(source.db, "commerce/access/v1", accountPolicy{Revision: 85, SingleSession: true}))
	inventoryPost(t, source.admin, "/commerce/action", commerceCommand{Action: "issue", Code: commerceCode{Kind: "credit", Amount: 100, Remaining: 3, Expires: time.Now().AddDate(0, 0, 1).Unix()}}, 200)
	raw, request := mergePlainInput(t, source.Server)
	target := newDirectSite(t, true)
	target.offer(t, "active", 2)
	inventoryPost(t, target.alice, "/portal/action", inventoryPurchase(target.user, target.plan, "0"), 200)
	target.finish(t)
	return source, target, raw, request, pay, created["id"]
}
func TestMergeBusinessTwice(t *testing.T) {
	src, dst, payload, request, payment, ticket := prepareBusinessMerge(t)
	before, e := current(dst.db)
	settlementCheck(t, e)
	var cert string
	settlementCheck(t, dst.db.QueryRow("SELECT cert FROM nodes WHERE id=?", "a").Scan(&cert))
	callMerge(t, dst.alice, "preview", request, payload, 401)
	review := callMerge(t, dst.admin, "preview", request, payload, 200)
	if review.Status != "blocked" || review.Preview != "" || !slices.ContainsFunc(review.Problems, func(v MergeConflict) bool { return v.Kind == "account" }) {
		t.Fatal("automatic identity merge", review.Status)
	}
	decideIdentity(&request, review)
	confirmed, ready := reviewMerge(t, dst.admin, request, payload)
	if ready.Status != "review" || ready.Payments["CNY"] != "1.10" || ready.Commission != "7" || ready.AttachmentBytes != 23 || ready.RX != "8192" || ready.TX != "4096" {
		t.Fatalf("preflight totals %+v", ready)
	}
	dst.expect(t, 2, "SELECT count(*) FROM commerce_accounts")
	dst.expect(t, 0, "SELECT count(*) FROM pay_orders")
	second := testConsole(t, dst.Server).login(t)
	callMerge(t, second, "apply", confirmed, payload, 409)
	applied := callMerge(t, dst.admin, "apply", confirmed, payload, 200)
	if applied.Status != "applied" || applied.Digest != ready.Digest || applied.Next <= before.Revision {
		t.Fatal("missing apply receipt", applied.Status)
	}
	if again := callMerge(t, dst.admin, "apply", confirmed, payload, 200); again.ID != applied.ID {
		t.Fatal("response retry applied changes twice")
	}
	user, sponsor := mappedMerge(t, ready, "account", src.user), mappedMerge(t, ready, "account", src.sponsor)
	if user == src.user || user == dst.user || user == sponsor {
		t.Fatal("reused customer by email")
	}
	sid, _, _ := src.sub(t)
	line := mappedMerge(t, ready, "service", sid)
	after, e := current(dst.db)
	settlementCheck(t, e)
	if !reflect.DeepEqual(before.Plan.Listeners, after.Plan.Listeners) || !reflect.DeepEqual(before.Plan.Routes, after.Plan.Routes) {
		t.Fatal("modified running listeners")
	}
	if !slices.ContainsFunc(after.Catalog.Services, func(v spec.Service) bool {
		return v.ID == line && v.Port == 21001 && v.Disabled && v.Owner == "portal-"+user
	}) {
		t.Fatalf("wrong parked port or owner %+v", after.Catalog.Services)
	}
	dst.expect(t, 1, "SELECT count(*) FROM nodes WHERE id=? AND cert=?", "a", cert)
	dst.expect(t, 4, "SELECT count(*) FROM commerce_accounts")
	dst.expect(t, 1, "SELECT count(*) FROM commerce_accounts WHERE id=? AND enabled=0 AND sponsor=?", user, sponsor)
	dst.expect(t, 204, "SELECT cents FROM commerce_accounts WHERE id=?", sponsor)
	dst.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", user)
	dst.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid' AND live=1 AND cents=100")
	dst.expect(t, 0, "SELECT count(*) FROM commerce_sessions WHERE account=?", user)
	dst.expect(t, 0, "SELECT count(*) FROM external_links")
	dst.expect(t, 0, "SELECT count(*) FROM commerce_codes")
	dst.expect(t, 0, "SELECT count(*) FROM observe_schedule")
	dst.expect(t, 0, "SELECT count(*) FROM kv WHERE k IN ('bots/delivery-v1','assistant/draft-test','website/test','portal-session-test')")
	dst.expect(t, 8192, "SELECT SUM(rx) FROM usage WHERE service=?", line)
	dst.expect(t, 1, "SELECT count(*) FROM commerce_tickets WHERE account=?", user)
	dst.expect(t, 1, "SELECT count(*) FROM commerce_replies WHERE actor=?", user)
	dst.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE account=? AND service=?", user, line)
	wallet, e := commissionWalletFor(dst.db, sponsor)
	settlementCheck(t, e)
	if wallet.Available != 7 || wallet.Reserved+wallet.Pending != 0 {
		t.Fatal("wrong independent commission balance")
	}
	pid := mappedMerge(t, ready, "payment", payment)
	info := dst.metadata(t, pid)
	if info.Merchant == src.gateway.Identity() || info.Recovery || info.ManualApproval != "" || info.Affiliate != nil || info.Delivery != "completed" {
		t.Fatal("imported payment remained actionable")
	}
	tid := mappedMerge(t, ready, "ticket", ticket)
	var meta ticketMeta
	settlementCheck(t, persist.Load(dst.db, "ticket/v1/"+tid, &meta))
	if len(meta.Files) != 1 {
		t.Fatal("attachment mapping")
	}
	var body []byte
	settlementCheck(t, persist.Load(dst.db, "ticket-file/v1/"+tid+"/"+meta.Files[0].ID, &body))
	if string(body) != "synthetic local receipt" {
		t.Fatal("attachment lost")
	}
	var ticketOptions ticketPolicy
	settlementCheck(t, persist.Load(dst.db, "ticket-files/v1", &ticketOptions))
	if ticketOptions.Enabled || ticketOptions.Bytes != len(body) {
		t.Fatal("attachment switched on or quota altered")
	}
	originalSession := dst.alice.cookie
	dst.alice.cookie = src.alice.cookie
	dst.alice.call(t, "GET /portal/state", "", 401)
	dst.alice.cookie = originalSession
	dst.alice.call(t, "GET /portal/state", "", 200)
	retry, again := reviewMerge(t, dst.admin, MergeRequest{Format: "backup", Plain: true, Fingerprint: src.fingerprint, SHA256: request.SHA256}, payload)
	if again.Balances != "0" || again.Commission != "0" || len(again.Payments) != 0 || again.AttachmentBytes != 0 || again.RX != "0" {
		t.Fatal("repeat import counted revenue or history")
	}
	twice := callMerge(t, dst.admin, "apply", retry, payload, 200)
	if twice.Status != "unchanged" || twice.Next != after.Revision {
		t.Fatal("second import made changes", twice.Status)
	}
	dst.expect(t, 1, "SELECT count(*) FROM pay_orders")
	dst.expect(t, 2, "SELECT count(*) FROM commerce_orders")
	dst.expect(t, 1, "SELECT count(*) FROM commerce_replies")
	settlementCheck(t, dst.commerceReconcile())
	dst.expect(t, 204, "SELECT cents FROM commerce_accounts WHERE id=?", sponsor)
	beforeSource, e := current(src.db)
	settlementCheck(t, e)
	if beforeSource.Revision != ready.Origin.Revision {
		t.Fatal("source changed")
	}
	t.Log("two nonempty controllers, one payment, remapped ports, separate balances, authenticated attachment and session isolation verified")
}
