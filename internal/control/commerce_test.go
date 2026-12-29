package control

import (
	"database/sql"
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"strings"
	"testing"
	"time"
)

func TestCommerceSettlement(t *testing.T) {
	s, c := fixture(t)
	c.Destinations = []spec.Destination{{ID: "dest", Name: "Private", Target: "not-public.example:443"}}
	c.Templates = []spec.Template{{ID: "t", Name: "Internal", Driver: "native", Protocol: "tcp", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "ix"}}}}
	submit(t, s, c, 1)
	peer := join(t, s, "ix")
	n := spec.NodeStatus{ID: "ix", Drivers: []string{"native", "limits-v1"}}
	exchange := func(applied, rejected int64, operation string) *spec.Assignment {
		t.Helper()
		rep, e := s.exchange(peer, spec.Report{Status: n, Applied: applied, Rejected: rejected, Operation: operation})
		if e != nil {
			t.Fatal(e)
		}
		return rep.Target
	}
	exchange(0, 0, "")
	tx := func(fn func(*sql.Tx) error) {
		t.Helper()
		if e := s.db.Update(fn); e != nil {
			t.Fatal(e)
		}
	}
	var user, other, code, plan string
	tx(func(q *sql.Tx) error {
		var e error
		other, e = commerceCreate(q, "other@local.test", []byte("x"), "")
		if e != nil {
			return e
		}
		var invite string
		if e = q.QueryRow("SELECT invite FROM commerce_accounts WHERE id=?", other).Scan(&invite); e != nil {
			return e
		}
		user, e = commerceCreate(q, "buyer@local.test", []byte("x"), invite)
		if e != nil {
			return e
		}
		if _, e = q.Exec("INSERT INTO kv VALUES('commerce-config',?)", []byte(`{"affiliate_bps":1000,"withdrawal":true}`)); e != nil {
			return e
		}
		p, e := commerceOffer(q, commercePlan{Name: "Test", Template: "t", Destination: "dest", Price: 1000, Days: 30, Stock: 1})
		if e != nil {
			return e
		}
		plan = p.(commercePlan).ID
		if _, e = q.Exec("INSERT INTO commerce_grants VALUES(?,?)", user, plan); e != nil {
			return e
		}
		for range 2 {
			if e = commerceCredit(q, user, "payment", "one", "CNY", 3000); e != nil {
				return e
			}
		}
		if commerceCredit(q, user, "payment", "one", "CNY", 4000) == nil || commerceCredit(q, other, "payment", "one", "CNY", 3000) == nil {
			t.Fatal("reused event")
		}
		x, e := commerceMakeCode(q, commerceCode{Kind: "discount", Amount: 2000, Remaining: 1, Expires: time.Now().Unix() + 3600})
		if e != nil {
			return e
		}
		code = x.(map[string]string)["code"]
		if _, e = commercePurchaseTx(q, other, commercePurchase{Plan: plan, Key: identity.Random(), Version: "0"}, "purchase"); e == nil {
			t.Fatal("unauthorized purchase")
		}
		return nil
	})
	check := func(id string, want int) {
		t.Helper()
		var cents int
		if e := s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", id).Scan(&cents); e != nil || cents != want {
			t.Fatalf("balance got %d, want %d %v", cents, want, e)
		}
	}
	check(user, 3000)
	versions := map[string]string{}
	buy := func(key, coupon, kind string) {
		t.Helper()
		tx(func(q *sql.Tx) error {
			if e := commerceSettleTx(q); e != nil {
				return e
			}
			if versions[key] == "" {
				_, _, version, e := readSubscription(q, user, plan)
				if e != nil {
					return e
				}
				versions[key] = version
			}
			_, e := commercePurchaseTx(q, user, commercePurchase{Plan: plan, Coupon: coupon, Key: key, Version: versions[key]}, kind)
			return e
		})
	}
	key := identity.Random()
	buy(key, code, "purchase")
	buy(key, code, "purchase")
	check(user, 2200)
	a := exchange(0, 0, "")
	if a == nil || len(a.Listeners) != 1 || a.Listeners[0].Limits.ExpiresAt == "" {
		t.Fatal("missing listener or expiry")
	}
	rollback := exchange(0, a.Generation, "")
	if rollback == nil || len(rollback.Listeners) > 0 {
		t.Fatal("no compensation")
	}
	exchange(rollback.Generation, 0, rollback.Operation)
	if e := s.commerceReconcile(); e != nil {
		t.Fatal(e)
	}
	check(user, 3000)
	check(other, 0)
	key = identity.Random()
	buy(key, code, "purchase")
	b := exchange(rollback.Generation, 0, rollback.Operation)
	exchange(b.Generation, 0, b.Operation)
	if e := s.commerceReconcile(); e != nil {
		t.Fatal(e)
	}
	buy(key, code, "purchase")
	check(user, 2200)
	check(other, 80)
	tx(func(q *sql.Tx) error {
		for _, uid := range []string{user, other} {
			st, e := commerceState(q, uid)
			if e != nil {
				return e
			}
			payload, _ := json.Marshal(st)
			if strings.Contains(string(payload), "not-public.example") || strings.Contains(string(payload), "Internal") || strings.Contains(string(payload), "10.1.0.1") {
				t.Fatal("leaked route")
			}
			if strings.Contains(string(payload), "10.1.0.2:20001") != (uid == user) {
				t.Fatal("wrong access", string(payload))
			}
		}
		return nil
	})
	buy(identity.Random(), "", "purchase")
	d := exchange(b.Generation, 0, b.Operation)
	if d.Listeners[0].Port != b.Listeners[0].Port || d.Listeners[0].Limits.ExpiresAt <= b.Listeners[0].Limits.ExpiresAt {
		t.Fatal("failed renewal")
	}
	exchange(d.Generation, 0, d.Operation)
	if e := s.commerceReconcile(); e != nil {
		t.Fatal(e)
	}
	check(user, 1200)
	check(other, 180)
	buy(identity.Random(), "", "stop")
	end := exchange(d.Generation, 0, d.Operation)
	if len(end.Listeners) != 0 {
		t.Fatal("stop left listener")
	}
	exchange(end.Generation, 0, end.Operation)
	if e := s.commerceReconcile(); e != nil {
		t.Fatal(e)
	}
	check(user, 1200)
	withdraw := identity.Random()
	tx(func(q *sql.Tx) error {
		for range 2 {
			if err := commerceWithdraw(q, other, withdraw, 50); err != nil {
				return err
			}
		}
		return nil
	})
	check(other, 130)
	tx(func(q *sql.Tx) error { return commerceSettleWithdrawal(q, identity.Hash(other+"/"+withdraw), false) })
	check(other, 180)
}

func TestCommercePortalIsolation(t *testing.T) {
	s, _ := fixture(t)
	visitor := testConsole(t, s)
	admin := visitor.login(t)
	account := `{"email":"alice@example.test","password":"secure-password!"}`
	second := `{"email":"bob@example.test","password":"secure-password!"}`
	act := "POST /commerce/action"
	visitor.call(t, "POST /portal/register", account, 403)
	admin.call(t, "POST /commerce/accounts", account, 200)
	admin.call(t, "POST /commerce/accounts", second, 200)
	admin.call(t, act, `{"action":"settings","settings":{"tickets":true}}`, 200)
	visitor.call(t, "GET /portal/state", "", 401)
	admin.call(t, "GET /portal/state", "", 401)
	user := func(c string) webClient {
		_, res := visitor.call(t, "POST /portal/login", c, 200)
		ck := res.Cookies()[0]
		if !ck.HttpOnly || !ck.Secure || ck.Name != commerceCookie {
			t.Fatal("unexpected login cookie")
		}
		u := visitor
		u.cookie = ck
		return u
	}
	alice, bob := user(account), user(second)
	alice.call(t, "GET /state", "", 401)
	alice.call(t, "POST /commerce/accounts", account, 401)
	alice.call(t, "POST /portal/action", `{"action":"adjust","amount":999}`, 403)
	alice.call(t, "POST /portal/action", `{"action":"purchase","target":"not-allowed"}`, 400)
	b, _ := alice.call(t, "POST /portal/action", `{"action":"create","subject":"network","text":"secret message"}`, 200)
	var created struct{ ID string }
	if json.Unmarshal(b, &created) != nil || created.ID == "" {
		t.Fatal("ticket")
	}
	bob.call(t, "GET /portal/ticket?id="+created.ID, "", 404)
	bob.call(t, "POST /portal/action", `{"action":"reply","id":"`+created.ID+`","text":"hello"}`, 404)
	admin.call(t, act, `{"action":"reply","id":"`+created.ID+`","text":"received"}`, 200)
	b, _ = alice.call(t, "GET /portal/ticket?id="+created.ID, "", 200)
	if !strings.Contains(string(b), "received") {
		t.Fatal("missing reply")
	}
	b, _ = bob.call(t, "GET /portal/state", "", 200)
	if strings.Contains(string(b), "alice@") || strings.Contains(string(b), "network") {
		t.Fatal("cross-account data")
	}
	admin.call(t, act, `{"action":"issue","code":{"kind":"credit","amount":100,"remaining":1,"expires":1}}`, 422)
	alice.call(t, "POST /portal/logout", "{}", 200)
	alice.call(t, "GET /portal/state", "", 401)
	bob.call(t, "GET /portal/state", "", 200)
}
