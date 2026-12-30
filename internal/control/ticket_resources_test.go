package control

import (
	"database/sql"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func ticketFixture(t *testing.T) *directSite {
	t.Helper()
	f := newDirectSite(t, true)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Tickets: true}}, 200)
	f.offer(t, "active", 2)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	return f
}
func newTicketCommand(f *directSite) ticketCommand {
	return ticketCommand{Action: "create", Account: f.user, Subject: "customer-private-topic", Text: "customer-private-message", Category: "service", Priority: "normal", Key: identity.Random()}
}
func TestTicketOnlyOwnedReferences(t *testing.T) {
	f := ticketFixture(t)
	resources := ticketCommand{Action: "resources", Account: f.user}
	raw := inventoryPost(t, f.alice, "/portal/tickets", resources, 200)
	for _, hidden := range []string{"private-template", "dest.test", "10.1.0.1", "tpl", `"ix"`, `"a"`, "private-test", "endpoint"} {
		if strings.Contains(string(raw), hidden) {
			t.Fatal("reference exposed a host or routing detail")
		}
	}
	list := accessRead[struct{ Items []ticketReference }](t, raw)
	kinds := []string{}
	for _, item := range list.Items {
		if item.Alias == "" || item.ID == "" {
			t.Fatal("empty reference")
		}
		kinds = append(kinds, item.Kind)
	}
	for _, required := range []string{"port", "subscription", "rule", "route", "tunnel"} {
		if !slices.Contains(kinds, required) {
			t.Fatalf("missing %s", required)
		}
	}
	inventoryPost(t, f.bob, "/portal/tickets", resources, 401)
	create := newTicketCommand(f)
	create.Resource = list.Items[0].ID
	other := create
	other.Account = f.sponsor
	inventoryPost(t, f.bob, "/portal/tickets", other, 404)
	receipt := accessRead[map[string]string](t, inventoryPost(t, f.alice, "/portal/tickets", create, 200))
	open := ticketCommand{Action: "open", Account: f.user, ID: receipt["id"]}
	raw = inventoryPost(t, f.alice, "/portal/tickets", open, 200)
	if !strings.Contains(string(raw), `"resource"`) || !strings.Contains(string(raw), "Limited") {
		t.Fatal("authorized link missing")
	}
	_, _, stamp := f.sub(t)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "stop", Account: f.user, ID: f.plan, SubscriptionVersion: stamp, Key: identity.Random()}, 200)
	f.finish(t)
	raw = inventoryPost(t, f.alice, "/portal/tickets", open, 200)
	if !strings.Contains(string(raw), `"revoked":true`) || strings.Contains(string(raw), "Limited") {
		t.Fatal("stale reference after withdrawal")
	}
	create.Key = identity.Random()
	inventoryPost(t, f.alice, "/portal/tickets", create, 404)
	create.Resource = ""
	create.Plan = f.plan
	inventoryPost(t, f.alice, "/portal/tickets", create, 404)
}

func TestTicketDiagnosisAndGroups(t *testing.T) {
	f := newDirectSite(t, true)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Tickets: true}}, 200)
	for _, id := range []string{"a", "ix"} {
		f.bonusNode(t, id)
	}
	cur, rec := selfCurrent(t, f.inventorySite)
	g := testCustomerGrant()
	g.AllowTest = true
	inventoryPost(t, f.admin, "/selfservice", selfCommand{Account: f.user, Action: "grant", Version: rec.Version, Revision: cur.Revision, Grant: &g}, 200)
	id := productCreate(t, f.inventorySite, manualSelfSource, 21000)
	original := identity.Random()
	var diagnosis customerDiagnosis
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		record, e := selfLoad(tx, f.user)
		if e != nil {
			return e
		}
		record.Groups = []selfGroup{{ID: identity.Random(), Name: "Private collection", Rules: []string{id}}}
		if e = persist.Save(tx, "selfservice/"+f.user, record); e != nil {
			return e
		}
		_, _, binding, e := diagnosisRule(tx, f.user, id)
		if e != nil {
			return e
		}
		diagnosis = customerDiagnosis{Account: f.user, Service: id, ID: original, Binding: binding, At: time.Now().Unix(), Status: "failed", Segments: 1, Failed: 1, Steps: []diagnosisStep{{State: "failed", Code: "failed"}}}
		return persist.Save(tx, diagnosisKey(original), diagnosis)
	}))
	query := ticketCommand{Action: "resources", Account: f.user, Diagnosis: original, Service: id}
	raw := inventoryPost(t, f.alice, "/portal/tickets", query, 200)
	view := accessRead[struct{ Selected, Summary string }](t, raw)
	if view.Selected == "" || view.Summary == "" || !strings.Contains(string(raw), "Private collection") || strings.Contains(string(raw), "45.244.") {
		t.Fatal("unsafe diagnosis preview or missing user group")
	}
	create := newTicketCommand(f)
	create.Resource, create.Diagnosis = view.Selected, identity.Random()
	inventoryPost(t, f.alice, "/portal/tickets", create, 403)
	create.Diagnosis = original
	receipt := accessRead[map[string]string](t, inventoryPost(t, f.alice, "/portal/tickets", create, 200))
	key := ticketCommand{Action: "open", ID: receipt["id"]}
	raw = inventoryPost(t, f.admin, "/commerce/tickets", key, 200)
	if !strings.Contains(string(raw), view.Summary) || strings.Contains(string(raw), original) {
		t.Fatal("private diagnosis ID exposed or missing summary")
	}
	diagnosis.At = time.Now().Add(-8 * 24 * time.Hour).Unix()
	settlementCheck(t, persist.Save(f.db, diagnosisKey(original), diagnosis))
	raw = inventoryPost(t, f.admin, "/commerce/tickets", key, 200)
	if !strings.Contains(string(raw), `"diagnosis_expired":true`) || strings.Contains(string(raw), view.Summary) {
		t.Fatal("stale test reused")
	}
}

type syntheticTicketTransport func(*http.Request) (*http.Response, error)

func (t syntheticTicketTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }
func ticketMessagingSite(t *testing.T) *directSite {
	t.Helper()
	f := ticketFixture(t)
	t.Setenv("HOPAXIS_TELEGRAM_ADMIN_ID", "98765")
	t.Setenv("HOPAXIS_DISCORD_ADMIN_ID", "54321")
	t.Setenv("HOPAXIS_DISCORD_APPLICATION_ID", "77777")
	for channel, seed := range map[string]string{"TELEGRAM": "98765:", "DISCORD": ""} {
		file := filepath.Join(t.TempDir(), channel)
		settlementCheck(t, os.WriteFile(file, []byte(seed+identity.Random()), 0600))
		t.Setenv("HOPAXIS_"+channel+"_BOT_TOKEN_FILE", file)
	}
	link := tgLink{Chat: identity.Hash("telegram/12345"), Generation: identity.Random(), Recipient: protectBotRecipient("telegram", f.user, "12345")}
	settlementCheck(t, persist.Save(f.db, tgAccountKey+f.user, link))
	settlementCheck(t, persist.Save(f.db, tgChatKey+link.Chat, f.user))
	d := discordLink{User: identity.Hash("77777/81234"), Generation: identity.Random(), Recipient: protectBotRecipient("discord", f.user, "81234")}
	settlementCheck(t, persist.Save(f.db, discordLinksKey, map[string]discordLink{f.user: d}))
	return f
}
func TestTicketPrivateNotifications(t *testing.T) {
	f := ticketMessagingSite(t)
	enabled := &ticketPush{Enabled: true, Telegram: true, Discord: true, Revision: 1}
	cfg := ticketCommand{Action: "preferences", Preferences: enabled}
	personal := cfg
	personal.Account = f.user
	inventoryPost(t, f.alice, "/portal/tickets", personal, 409)
	inventoryPost(t, f.bob, "/portal/tickets", personal, 401)
	inventoryPost(t, f.admin, "/commerce/tickets", cfg, 200)
	inventoryPost(t, f.alice, "/portal/tickets", personal, 200)
	inventoryPost(t, f.alice, "/portal/tickets", personal, 409)
	create := newTicketCommand(f)
	receipt := accessRead[map[string]string](t, inventoryPost(t, f.alice, "/portal/tickets", create, 200))
	inventoryPost(t, f.alice, "/portal/tickets", create, 200)
	letters := func(active int) []botLetter {
		t.Helper()
		var q []botLetter
		settlementCheck(t, persist.Load(f.db, botDeliveryKey, &q))
		count := 0
		for _, item := range q {
			if !item.Ticket || strings.Contains(item.Text, "private") || strings.Contains(item.Text, "@") {
				t.Fatal("private fields in notification")
			}
			if item.Done == 0 {
				count++
			}
		}
		if count != active {
			t.Fatalf("got %d pending notifications, wanted %d", count, active)
		}
		return q
	}
	letters(2)
	admin := func(action string) {
		read := ticketCommand{Action: "open", ID: receipt["id"]}
		thread := accessRead[struct{ Version string }](t, inventoryPost(t, f.admin, "/commerce/tickets", read, 200))
		inventoryPost(t, f.admin, "/commerce/tickets", ticketCommand{Action: action, ID: read.ID, Version: thread.Version, Text: "private-staff-" + action}, 200)
	}
	admin("note")
	letters(2)
	admin("reply")
	letters(4)
	attempts := 0
	tr := syntheticTicketTransport(func(req *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(req.Body)
		settlementCheck(t, err)
		if strings.Contains(string(data), "private") {
			t.Fatal("body or note leaked")
		}
		attempts++
		code := 200
		if attempts < 5 {
			code = 503
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"ok":true,"id":"43210"}`)), Header: http.Header{}}, nil
	})
	f.flushBotQueue(t.Context(), tr)
	q := letters(4)
	if attempts != 4 || q[0].Attempts != 1 || q[0].Next <= time.Now().Unix() {
		t.Fatal("retry not scheduled")
	}
	for i := range q {
		q[i].Next = time.Now().Unix()
	}
	settlementCheck(t, persist.Save(f.db, botDeliveryKey, q))
	f.flushBotQueue(t.Context(), tr)
	letters(0)
	if attempts != 10 {
		t.Fatal("did not complete 2 TG and 2 Discord DM retries")
	}
	admin("close")
	letters(2)
	personal.Preferences = &ticketPush{Revision: 2}
	inventoryPost(t, f.alice, "/portal/tickets", personal, 200)
	letters(0)
	admin("reopen")
	letters(0)
	personal.Preferences = &ticketPush{Enabled: true, Telegram: true, Revision: 3}
	inventoryPost(t, f.alice, "/portal/tickets", personal, 200)
	admin("reply")
	letters(1)
	settlementCheck(t, persist.Save(f.db, tgAccountKey+f.user, tgLink{}))
	f.flushBotQueue(t.Context(), tr)
	letters(0)
	if attempts != 10 {
		t.Fatal("sent after opt-out or unlink")
	}
}

// Delete a real thread before the outbox is drained. Even a valid,
// opted-in chat must no longer receive the queued status messages.
func TestTicketPurgeDropsQueuedEvents(t *testing.T) {
	site := ticketMessagingSite(t)
	f := ticketWorkflow{site.inventorySite, t}
	opt := ticketCommand{Action: "preferences", Preferences: &ticketPush{Enabled: true, Telegram: true, Revision: 1}}
	f.manage(opt, 200)
	f.userPost(opt, 200)
	_, id := f.create("confidential")
	for _, action := range []string{"start", "resolve", "close"} {
		f.manage(f.current(id, action), 200)
	}
	var q []botLetter
	settlementCheck(t, persist.Load(f.db, botDeliveryKey, &q))
	if len(q) != 4 || !strings.Contains(q[1].Text, "处理中") || !strings.Contains(q[2].Text, "已解决") {
		t.Fatal("missing public stage events")
	}
	for _, item := range q {
		if strings.Contains(item.Text, "confidential") || item.TicketID != id {
			t.Fatal("invalid ticket event")
		}
	}
	remove := f.current(id, "delete")
	remove.Confirm = "永久删除"
	f.manage(remove, 200)
	settlementCheck(t, persist.Load(f.db, botDeliveryKey, &q))
	for _, item := range q {
		if item.Done == 0 || item.Text != "" {
			t.Fatal("archive did not cancel all queued messages")
		}
	}
	// A stale copy restored independently of the ticket is also blocked
	// by the delivery-time ownership check.
	q[0].Text = "stale"
	q[0].Done = 0
	settlementCheck(t, persist.Save(f.db, botDeliveryKey, q))
	f.flushBotQueue(t.Context(), syntheticTicketTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("deleted ticket was delivered")
		return nil, nil
	}))
	settlementCheck(t, persist.Load(f.db, botDeliveryKey, &q))
	for _, item := range q {
		if item.Done == 0 || item.Text != "" {
			t.Fatal("deleted ticket left queued")
		}
	}
}
