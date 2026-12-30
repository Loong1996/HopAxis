package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// Use the same reviewed statements for fixtures on all three engines.
func mobileNodeFixture(tx *sql.Tx, id string, raw []byte) error {
	if _, err := tx.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", id, "", 0); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE nodes SET cert=? WHERE id=?", "test", id); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE nodes SET status=? WHERE id=?", raw, id)
	return err
}

func TestMobileCustomer(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	now := time.Now().UTC()
	expiry := now.Add(48 * time.Hour).Unix()
	var a, b string
	err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		a, err = commerceCreate(tx, "alice@example.test", []byte("test"), "")
		if err != nil {
			return err
		}
		b, err = commerceCreate(tx, "bob@example.test", []byte("test"), "")
		if err != nil {
			return err
		}
		for _, r := range []struct {
			account, service string
			until            int64
		}{
			{a, "own", expiry}, {a, "sg-own", expiry + 1}, {a, "ended", now.Unix()}, {a, "stopped", 0}, {b, "other", expiry - 1}} {
			if _, err = tx.Exec("INSERT INTO commerce_plans VALUES(?,1,?)", r.service, []byte("{}")); err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO commerce_subscriptions(account,plan,service,expires) VALUES(?,?,?,?)", r.account, r.service, r.service, r.until); err != nil {
				return err
			}
		}
		rec := selfRecord{Sources: map[string]selfSource{"sg-own": {ID: "sg-own", Grant: selfGrant{Enabled: true, ExpiresAt: renewalExpiry(expiry + 1), Limits: &spec.ServiceLimits{QuotaBytes: 300}}, ExtraBytes: 20}}}
		if err = persist.Save(tx, "selfservice/"+a, rec); err != nil {
			return err
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		cur.Catalog.Services = []spec.Service{
			{ID: "own", Owner: "portal-" + a, Limits: &spec.ServiceLimits{QuotaBytes: 200, ExpiresAt: renewalExpiry(expiry)}},
			{ID: "other", Owner: "portal-" + b, Limits: &spec.ServiceLimits{QuotaBytes: 200, ExpiresAt: renewalExpiry(expiry - 1)}},
		}
		for _, id := range []string{"entry1", "entry2"} {
			cur.Plan.Routes = append(cur.Plan.Routes, spec.Route{Entry: id, ServiceID: "own"}, spec.Route{Entry: id, ServiceID: "other"})
			used := uint64(40)
			if id == "entry2" {
				used = 180
			}
			st := spec.NodeStatus{ID: id, LastSeen: &now, Limits: &spec.LimitReport{Entries: []spec.LimitUsage{{ServiceID: "own", UsedBytes: used}, {ServiceID: "other", UsedBytes: 9999}}}}
			raw, _ := json.Marshal(st)
			if err = mobileNodeFixture(tx, id, raw); err != nil {
				return err
			}
		}
		cur.Revision++
		raw, _ := json.Marshal(cur)
		h, _ := json.Marshal(spec.History{Revision: cur.Revision, CreatedAt: now})
		_, err = tx.Exec("INSERT INTO versions VALUES(?,?,?)", cur.Revision, raw, h)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	login := func(id string) webClient {
		w := httptest.NewRecorder()
		if err := s.commerceSession(w, id); err != nil {
			t.Fatal(err)
		}
		c := guest
		c.cookie = w.Result().Cookies()[0]
		return c
	}
	const path = "GET /portal/mobile"
	hdr := func(r *http.Request) {
		r.Header.Set("X-HopAxis-Portal", "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	get := func(c webClient) mobileCustomer {
		raw, resp := c.call(t, path, "", 200, hdr)
		var out mobileCustomer
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&out) != nil || len(out.Session) != 32 || out.Now < now.Unix() || len(raw) > 512 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal(string(raw))
		}
		for _, key := range []string{a, b, "entry", "own", "other", "@example", c.cookie.Value} {
			if bytes.Contains(raw, []byte(key)) {
				t.Fatal("private field", key)
			}
		}
		return out
	}
	guest.call(t, path, "", 401, hdr)
	guest.login(t).call(t, path, "", 401, hdr)
	alice, bob := login(a), login(b)
	alice.call(t, path, "", 403)
	alice.call(t, path+"?account="+b, "", 400, hdr)
	for k, v := range map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://untrusted.example", supportHeader: "bogus"} {
		alice.call(t, path, "", 403, hdr, func(r *http.Request) { r.Header.Set(k, v) })
	}
	alice.call(t, path, "", 401, hdr, func(r *http.Request) { r.Header.Set("Authorization", "Bearer key") })
	first := get(alice)
	if first.Active != 2 || first.Expires != expiry || first.Quota != 200 || first.Remaining != 20 || first.Incomplete {
		t.Fatal(first)
	}
	if get(alice).Session != first.Session || get(login(a)).Session == first.Session {
		t.Fatal("session bounds")
	}
	if other := get(bob); other.Active != 1 || other.Expires != expiry-1 || other.Remaining != 0 || other.Quota != 200 || other.Session == first.Session {
		t.Fatal(other)
	}
	for _, id := range []string{"entry1", "entry2"} {
		if _, err := s.db.Exec("UPDATE nodes SET cert=? WHERE id=?", "", id); err != nil {
			t.Fatal(err)
		}
	}
	if partial := get(alice); !partial.Incomplete || partial.Remaining != 320 || partial.Quota != 320 {
		t.Fatal(partial)
	}
	if stale := get(bob); !stale.Incomplete || stale.Quota != 0 {
		t.Fatal(stale)
	}
	alice.call(t, "POST /portal/logout", "{}", 200)
	alice.call(t, path, "", 401, hdr)
	if _, err := s.db.Exec("UPDATE commerce_accounts SET enabled=0 WHERE id=?", b); err != nil {
		t.Fatal(err)
	}
	bob.call(t, path, "", 401, hdr)
}

func TestMobileCustomerSharedQuota(t *testing.T) {
	s, _ := fixture(t)
	now := time.Now().UTC()
	err := s.db.Update(func(tx *sql.Tx) error {
		rule := accountLimitRule{Account: "alice", Version: 3, Enabled: true, QuotaBytes: 1000, MultiplierMilli: 2000, Direction: "total", Cycle: "daily", ResetDay: 1}
		if err := persist.Save(tx, accountLimitKey, map[string]accountLimitRule{"alice": rule}); err != nil {
			return err
		}
		node := spec.NodeStatus{ID: "entry", Drivers: []string{spec.AccountLimitFeature}, LastSeen: &now}
		data, _ := json.Marshal(node)
		if err := mobileNodeFixture(tx, "entry", data); err != nil {
			return err
		}
		p := &accountPool{rule: rule, rx: 400, tx: 20, reported: map[string]bool{"route": true},
			nodes: map[string]*accountFeedback{"entry": {entries: []string{"route"}, at: now}}}
		runtime := &accountLimitRuntime{revision: 7, day: now.Format(time.DateOnly), pools: map[string]*accountPool{"alice": p}}
		var mine, other, stale mobileCustomer
		if e := mine.shared(tx, "alice", now, 7, runtime); e != nil {
			return e
		}
		if e := other.shared(tx, "bob", now, 7, runtime); e != nil {
			return e
		}
		if e := stale.shared(tx, "alice", now, 8, runtime); e != nil {
			return e
		}
		if mine.Remaining != 160 || mine.Quota != 1000 || mine.Incomplete || other.Quota != 0 || stale.Quota != 0 || !stale.Incomplete {
			t.Errorf("mine=%+v other=%+v stale=%+v", mine, other, stale)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMobileCustomerAppGate(t *testing.T) {
	s, err := Open(Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "light"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := testConsole(t, s)
	c.call(t, "GET /portal/mobile", "", 404, func(r *http.Request) { r.Header.Set("X-HopAxis-Portal", "1") })
}

func TestMobileCustomerQuota(t *testing.T) {
	l := &spec.ServiceLimits{QuotaBytes: 100, Bonus: &spec.BonusPolicy{Grants: []spec.BonusGrant{{ID: "grant", Bytes: 50, Expires: 501}}}}
	for _, u := range []spec.LimitUsage{{Paused: "storage"}, {NextReset: renewalExpiry(500)}, {}, {Bonus: &spec.BonusReport{Grants: []spec.BonusUse{{ID: "grant", Remaining: 51}}}}} {
		out := mobileCustomer{Now: 500}
		out.entry(l, u)
		if out.Quota != 0 || !out.Incomplete {
			t.Fatal(out)
		}
	}
	out := mobileCustomer{Now: 500}
	out.entry(l, spec.LimitUsage{UsedBytes: 130, Bonus: &spec.BonusReport{Grants: []spec.BonusUse{{ID: "grant", Remaining: 20}}}})
	out.offer(100, 200)
	if out.Quota != 150 || out.Remaining != 20 || out.Incomplete {
		t.Fatal(out)
	}
	out.Now = 501
	out.entry(l, spec.LimitUsage{UsedBytes: 130})
	if out.Quota != 100 || out.Remaining != 0 {
		t.Fatal(out)
	}
}

func TestMobileCustomerUpdateHeaders(t *testing.T) {
	t.Setenv("HOPAXIS_MIRROR_ONLY", "")
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	s, _ := fixture(t)
	g := testConsole(t, s)
	const path = "GET /public/mobile"
	android := func(r *http.Request) { r.Header.Set("X-HopAxis-Platform", "android") }
	release := updatecenter.Release{Version: "v2.4.0", AndroidUnsigned: true}
	s.updateBadge(updateSettings{Release: release})
	raw, _ := g.call(t, path, "", 200)
	if strings.TrimSpace(string(raw)) != "{}" {
		t.Fatal(string(raw))
	}
	raw, _ = g.call(t, path, "", 200, android)
	if !strings.Contains(string(raw), `"android_unsigned":"v2.4.0"`) || strings.Contains(string(raw), `"android":`) {
		t.Fatal(string(raw))
	}
	release.IOS = true
	s.updateBadge(updateSettings{Release: release})
	raw, _ = g.call(t, path, "", 200)
	if !strings.Contains(string(raw), `"ios":"v2.4.0"`) || strings.Contains(string(raw), "android") {
		t.Fatal(string(raw))
	}
}
