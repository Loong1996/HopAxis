package control

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCustomerExternalOptInAndSchedule(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	chatEnvironment(t, "telegram", true)
	chatPolicyOn(t, s, "telegram", botChannel{Personal: true})
	guest := testConsole(t, s)
	admin := guest.login(t)
	const address = "personal@example.test"
	user, id := bulletinUser(t, s, guest, address)
	_, other := bulletinUser(t, s, guest, "other@example.test")
	bindChat(t, s, "telegram", id, botTestUser, false)
	const post = "POST /portal/reminders"
	const cfg = "POST /notifications/customers"
	const get = "GET /portal/reminders?account="
	user.call(t, get+other, "", 401)
	user.call(t, cfg, "{}", 401)
	admin.call(t, cfg, `{"enabled":true,"copy":true,"hours":0}`, 422)
	admin.call(t, cfg, `{"enabled":true,"copy":true,"hours":1}`, 200)
	admin.call(t, cfg, `{"enabled":true,"copy":true,"hours":2}`, 409)
	mail := notify.Target{Kind: "smtp", User: "from@example.test", Recipient: "admin@example.test", Server: "smtp.example.test:465", Secret: "never-send"}
	settlementCheck(t, s.saveNotices(noticeSettings{Channels: []noticeChannel{{true, mail}}, Threshold: 80}))
	type settings struct {
		Account     string             `json:"account"`
		Preferences externalPreference `json:"preferences"`
		Review      string             `json:"review"`
	}
	read := func() settings {
		data, _ := user.call(t, get+id, "", 200)
		if strings.Contains(string(data), mail.Recipient) || strings.Contains(string(data), mail.Secret) {
			t.Fatal("mail details leaked")
		}
		return accessRead[settings](t, data)
	}
	v := read()
	v.Preferences.Expiry.Email = true
	user.call(t, post, accessJSON(v), 422)
	settlementCheck(t, persist.Save(s.db, verifiedEmailKey(id), identity.Hash(address)))
	v = read()
	v.Preferences.Expiry = externalChannels{Email: true, Telegram: true}
	v.Preferences.Quota.Email = true
	v.Preferences.News.Telegram = true
	v.Preferences.Copy = true
	user.call(t, post, accessJSON(v), 200)
	user.call(t, post, accessJSON(v), 409)
	now := time.Now().UTC()
	until := now.Add(72 * time.Hour).Unix()
	plan := commercePlan{ID: "p", Name: "月度", Limits: spec.ServiceLimits{QuotaBytes: 200}}
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO commerce_plans VALUES(?,1,?)", plan.ID, []byte(accessJSON(plan))); e != nil {
			return e
		}
		if _, e := tx.Exec("INSERT INTO commerce_subscriptions VALUES(?,?,?,?)", id, "p", "private-service", until); e != nil {
			return e
		}
		st := spec.NodeStatus{ID: "entry", LastSeen: &now, Limits: &spec.LimitReport{Entries: []spec.LimitUsage{{ServiceID: "private-service", UsedBytes: 160}}}}
		if _, e := tx.Exec("INSERT INTO nodes(id,cert,status) VALUES(?,?,?)", "entry", "test", []byte(accessJSON(st))); e != nil {
			return e
		}
		cur := snapshot{Revision: 2, Catalog: spec.Catalog{Services: []spec.Service{{ID: "private-service", Owner: "portal-" + id, Limits: &spec.ServiceLimits{QuotaBytes: 200, ExpiresAt: renewalExpiry(until)}}}}, Plan: spec.Plan{Routes: []spec.Route{{Entry: "entry", ServiceID: "private-service"}}}}
		_, e := tx.Exec("INSERT INTO versions VALUES(?,?,?)", cur.Revision, []byte(accessJSON(cur)), []byte("{}"))
		return e
	}))
	draft := bulletinDraft{bulletinText: bulletinText{Title: "定时公告", Body: "**维护**", Rich: true, Popup: true, Release: "v2.0.0", PublishAt: now.Unix() + 30}, Audience: "accounts", Accounts: []string{id}, Push: true}
	create := bulletinCommand{Action: "create", Version: "0", Item: &draft}
	draft.Release = "invalid"
	admin.call(t, "POST /bulletins", accessJSON(create), 422)
	draft.Release = "v2.0.0"
	admin.call(t, "POST /bulletins", accessJSON(create), 200)
	delivered := map[string][]string{}
	send := func(_ context.Context, to notify.Target, text string) error {
		delivered[to.Recipient] = append(delivered[to.Recipient], text)
		if to.Recipient == address && len(delivered[address]) == 1 {
			return errors.New("simulated outage")
		}
		return nil
	}
	dm := func(_ context.Context, channel, to, text string) error {
		if channel != "telegram" || to != botTestUser {
			t.Fatal("wrong binding")
		}
		delivered[to] = append(delivered[to], text)
		return nil
	}
	dispatch := func(offset time.Duration) { s.dispatchExternal(t.Context(), now.Add(offset), send, dm) }
	dispatch(0)
	if len(delivered) != 3 || len(delivered[address]) != 1 || !strings.Contains(delivered[address][0], "80%") || !strings.Contains(delivered[mail.Recipient][0], id) || strings.Contains(delivered[botTestUser][0], "公告") {
		t.Fatalf("unexpected first deliveries %#v", delivered)
	}
	dispatch(time.Minute)
	if len(delivered[address]) != 1 || len(delivered[botTestUser]) != 1 {
		t.Fatal("frequency violation")
	}
	dispatch(16 * time.Minute)
	if len(delivered[address]) != 2 || len(delivered[mail.Recipient]) != 1 {
		t.Fatal("independent retry")
	}
	dispatch(time.Hour)
	dispatch(3 * time.Hour)
	if len(delivered[botTestUser]) != 2 || !strings.Contains(delivered[botTestUser][1], "定时公告") || len(delivered[address]) != 2 {
		t.Fatal("schedule or deduplication", delivered)
	}
	bindChat(t, s, "telegram", id, "5000000002", false)
	dispatch(50 * time.Hour)
	if len(delivered[botTestUser]) != 2 {
		t.Fatal("binding changed")
	}
	v = read()
	v.Preferences = externalPreference{Days: 7, Percent: 80, Version: v.Preferences.Version}
	user.call(t, post, accessJSON(v), 200)
	dispatch(73 * time.Hour)
	if len(delivered[address]) != 3 {
		t.Fatal("unsubscribe")
	}
}
