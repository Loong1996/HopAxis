package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type portalLedgerSite struct {
	*Server
	guest, admin webClient
	alice, bob   string
	password     string
}

func newPortalLedgerSite(t *testing.T) *portalLedgerSite {
	t.Helper()
	selectFixtureStore(t)
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	guest := testConsole(t, s)
	f := &portalLedgerSite{s, guest, guest.login(t), "", "", identity.Random()}
	for name, id := range map[string]*string{"alice": &f.alice, "bob": &f.bob} {
		body, _ := f.admin.call(t, "POST /commerce/accounts", f.credentials(name), 200)
		var result struct{ ID string }
		settlementCheck(t, json.Unmarshal(body, &result))
		*id = result.ID
	}
	// Synthetic rows only. No gateway, settlement, purchase or deployment.
	start := time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC).Unix()
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO commerce_plans VALUES(?,1,?)", "ledger-plan", []byte(`{"name":"刷新","public":true}`))
		if err != nil {
			return err
		}
		var balance int64
		for i := range 262 {
			owner, at, note := f.alice, start+86400, fmt.Sprintf("note-%d", i)
			state := "completed"
			delta, price := int64(1), int64(1)
			switch i {
			case 0:
				at, delta, price = start, 1234, 1234
			case 1:
				at, delta, price, state = start+86399, -1234, 1234, "failed"
			case 2:
				delta = 0
			case 259:
				note = "<b>private</b>"
			case 260:
				note = "刷新"
			case 261:
				owner, note, delta, price, balance = f.bob, "bob-only", 7654, 7654, 0
			}
			balance += delta
			_, err = tx.Exec("INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at) VALUES(?,?,?,?,?,?,?)",
				fmt.Sprint("private-ref-", i), owner, "adjust", delta, balance, note, at)
			if err != nil {
				return err
			}
			id := identity.Hash(fmt.Sprint(i))
			_, err = tx.Exec("INSERT INTO commerce_orders(id,account,plan,service,kind,charged,expires,created,state,commission,digest) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
				id, owner, "ledger-plan", "private-route", "purchase", price, at+86400, at, state, 0, "private-digest")
			if err != nil {
				return err
			}
		}
		if _, err = tx.Exec("UPDATE commerce_accounts SET cents=cents+? WHERE id=?", 258, f.alice); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE commerce_accounts SET cents=cents+? WHERE id=?", 7654, f.bob); err != nil {
			return err
		}
		return persist.Save(tx, "commerce-term/"+identity.Hash("260"), commerceTerm{PeriodDays: 2, Quantity: 1, UnitPrice: 1, Days: 2, Subtotal: 1})
	}))
	return f
}

func (f *portalLedgerSite) credentials(name string) string {
	return fmt.Sprintf(`{"email":"%s@ledger.test","password":%q}`, name, f.password)
}

func (f *portalLedgerSite) login(t *testing.T, name string) webClient {
	t.Helper()
	c := f.guest
	_, response := c.call(t, "POST /portal/login", f.credentials(name), 200)
	c.cookie = response.Cookies()[0]
	return c
}

type portalLedgerResult struct {
	Account, Session, First, Next, Type string
	Export                              bool
	Summary                             *portalLedgerSummary
	Items                               []struct {
		Account, Note, ID, State string
		Cents, At                int64
		Term                     *commerceTerm
		Suffix                   string `json:"order_suffix"`
	}
}

func portalLedgerRead(t *testing.T, c webClient, q portalLedgerRequest, status int) portalLedgerResult {
	t.Helper()
	data, err := json.Marshal(q)
	settlementCheck(t, err)
	body, _ := c.call(t, "POST /portal/ledger", string(data), status)
	var page portalLedgerResult
	settlementCheck(t, json.Unmarshal(body, &page))
	if status != 200 {
		if page.Items != nil || page.Session != "" || page.Summary != nil {
			t.Fatal("data returned on error")
		}
		return page
	}
	if page.Account != q.Account || page.Session == "" || page.Export != q.Export || page.Type != q.Type || page.Items == nil {
		t.Fatal("invalid page envelope")
	}
	for _, forbidden := range []string{"private-route", "private-digest", "private-ref", "@ledger.test", c.cookie.Value, identity.Hash(c.cookie.Value)} {
		if strings.Contains(string(body), forbidden) {
			t.Fatal("private field leaked")
		}
	}
	for _, row := range page.Items {
		if !q.Export && row.Account != q.Account || q.Export && row.Account != "" {
			t.Fatal("wrong account in list or identifying data in export")
		}
	}
	if q.Export {
		for _, key := range []string{`"note"`, `"id"`, `"plan"`, "ledger-plan", "private", "刷新"} {
			if strings.Contains(string(body), key) {
				t.Fatalf("unredacted field %s", key)
			}
		}
	}
	return page
}

func TestPortalLedgerHistory(t *testing.T) {
	f := newPortalLedgerSite(t)
	c := f.login(t, "alice")
	for _, kind := range []string{"orders", "ledger"} {
		q := portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: f.alice, Type: kind}}
		first := portalLedgerRead(t, c, q, 200)
		if len(first.Items) != 50 || first.Next == "" || first.First == "" || first.Summary.Count != 261 {
			t.Fatal("missing older history")
		}
		if kind == "orders" {
			if first.Summary.Completed != 1493 || first.Items[0].Term.PeriodDays != 2 {
				t.Fatal("incorrect completed amount or purchase term")
			}
		} else {
			if first.Summary.Income != 1492 || first.Summary.Expense != 1234 || first.Items[0].Note != "刷新" {
				t.Fatal("incorrect balance summary or note")
			}
			_, err := f.db.Exec("INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at) VALUES(?,?,?,?,?,?,?)", "new", f.alice, "adjust", 5, 263, "new", time.Now().Unix())
			settlementCheck(t, err)
		}
		q.Session = first.Session
		for _, export := range []bool{false, true} {
			q.Cursor, q.Export = first.First, export
			count := 0
			for q.Cursor != "" {
				page := portalLedgerRead(t, c, q, 200)
				if len(page.Items) == 0 || page.Summary != nil || count > 261 {
					t.Fatal("cursor failed to advance")
				}
				for _, item := range page.Items {
					i := 260 - count
					id := identity.Hash(fmt.Sprint(i))
					if kind == "orders" {
						if !export && item.ID != id || export && item.Suffix != id[len(id)-8:] {
							t.Fatalf("wrong order at %d", i)
						}
					} else if !export && i < 259 && item.Note != fmt.Sprint("note-", i) {
						t.Fatalf("wrong movement at %d", i)
					}
					count++
				}
				q.Cursor = page.Next
			}
			if count != 261 {
				t.Fatalf("got %d %s", count, kind)
			}
		}
		q.Cursor, q.Export = "", false
		q.From, q.To = "2024-02-29", "2024-02-29"
		value := int64(1234)
		q.Min, q.Max = &value, &value
		page := portalLedgerRead(t, c, q, 200)
		if len(page.Items) != 2 || page.Items[0].At-page.Items[1].At != 86399 {
			t.Fatal("lost UTC date boundary")
		}
		q.State = map[string]string{"orders": "failed", "ledger": "out"}[kind]
		page = portalLedgerRead(t, c, q, 200)
		if page.Summary.Count != 1 || page.Items[0].At%86400 != 86399 || page.Summary.Completed != 0 || kind == "ledger" && page.Summary.Expense != value {
			t.Fatal("state filter or summary")
		}
		q.Cursor, q.Export = page.First, true
		if got := portalLedgerRead(t, c, q, 200); len(got.Items) != 1 || got.Items[0].At != page.Items[0].At {
			t.Fatal("export changed filters")
		}
	}
	q := portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: f.alice, Type: "ledger", State: "zero"}}
	if got := portalLedgerRead(t, c, q, 200); got.Summary.Count != 1 || got.Items[0].Cents != 0 {
		t.Fatal("zero amount lost")
	}
	q.From = "2099-01-01"
	if got := portalLedgerRead(t, c, q, 200); got.Summary.Count != 0 || len(got.Items) != 0 || got.Next != "" {
		t.Fatal("invalid empty state")
	}
}

func TestPortalLedgerIsolation(t *testing.T) {
	f := newPortalLedgerSite(t)
	a, b := f.login(t, "alice"), f.login(t, "bob")
	q := portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: f.alice, Type: "ledger"}}
	key := a
	key.token = "not-a-portal-login"
	for _, c := range []webClient{f.guest, f.admin, b, key} {
		portalLedgerRead(t, c, q, 401)
	}
	a.call(t, "POST /portal/ledger", "{}", 401)
	a.call(t, "POST /portal/ledger", `{"extra":true}`, 400)
	a.call(t, "POST /portal/ledger", "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	a.call(t, "POST /portal/ledger", "{}", 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	for _, bad := range []string{`"min_cents":-1`, `"min_cents":1.01`, `"max_cents":100000000001`, `"min_cents":3,"max_cents":2`,
		`"from":"2024-03-01","to":"2024-02-29"`, `"from":"2023-02-29"`, `"state":"completed"`, `"state":"OR 1=1"`} {
		a.call(t, "POST /portal/ledger", fmt.Sprintf(`{"account":%q,"type":"ledger",%s}`, f.alice, bad), 400)
	}
	first := portalLedgerRead(t, a, q, 200)
	q.Session, q.Cursor = first.Session, first.Next
	q.State = "in"
	portalLedgerRead(t, a, q, 400)
	q.State, q.Type = "", "orders"
	portalLedgerRead(t, a, q, 400)
	q.Type, q.Export, q.Cursor = "ledger", true, "bad"
	portalLedgerRead(t, a, q, 400)
	q.Cursor = first.First
	portalLedgerRead(t, b, q, 401)
	fresh := f.login(t, "alice")
	portalLedgerRead(t, fresh, q, 401)
	q.Session = portalLedgerRead(t, fresh, portalLedgerRequest{portalLedgerFilter: q.portalLedgerFilter}, 200).Session
	portalLedgerRead(t, fresh, q, 400)
	q.Account, q.Session = f.bob, ""
	bob := portalLedgerRead(t, b, portalLedgerRequest{portalLedgerFilter: q.portalLedgerFilter}, 200)
	if bob.Summary.Count != 1 || bob.Items[0].Note != "bob-only" {
		t.Fatal("cross-account history")
	}
	q.Session = bob.Session
	portalLedgerRead(t, b, q, 400)
	q.Account, q.Session = f.alice, first.Session
	a.call(t, "POST /portal/logout", "{}", 200)
	portalLedgerRead(t, a, q, 401)
	_, err := f.db.Exec("DELETE FROM commerce_sessions WHERE account=?", f.bob)
	settlementCheck(t, err)
	_, err = f.db.Exec("INSERT INTO commerce_sessions VALUES(?,?,?)", identity.Hash(b.cookie.Value), f.bob, 0)
	settlementCheck(t, err)
	portalLedgerRead(t, b, portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: f.bob, Type: "ledger"}}, 401)

	pending := identity.Hash("pending")
	at := time.Now().Unix()
	_, err = f.db.Exec("INSERT INTO commerce_orders(id,account,plan,service,kind,charged,expires,created,state,commission,digest) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		pending, f.alice, "ledger-plan", "private-route", "purchase", 1234, at+86400, at, "pending", 0, "private-digest")
	settlementCheck(t, err)
	q = portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: f.alice, Type: "orders"}}
	page := portalLedgerRead(t, fresh, q, 200)
	if page.Summary.Pending != 1234 {
		t.Fatal("missing pending order")
	}
	q.Cursor, q.Session = page.Next, page.Session
	_, err = f.db.Exec("UPDATE commerce_orders SET state=? WHERE id=? AND state='pending'", "completed", pending)
	settlementCheck(t, err)
	portalLedgerRead(t, fresh, q, 409)
	q.Export, q.Cursor = true, page.First
	portalLedgerRead(t, fresh, q, 409)
	_, err = f.db.Exec("UPDATE commerce_accounts SET enabled=0 WHERE id=?", f.alice)
	settlementCheck(t, err)
	portalLedgerRead(t, fresh, q, 401)
	f.apps.value.Store(&appSnapshot{appDefaults("light"), make(chan struct{})})
	portalLedgerRead(t, fresh, q, 404)
}
