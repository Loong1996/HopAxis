package control

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/xml"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

const customerStatement = "/portal/statements/"
const adminStatement = "/commerce/statements/"

func statementPreview(t *testing.T, c webClient, root string, q statementQuery) (statementQuery, statementSummary) {
	t.Helper()
	out := accessRead[statementSummary](t, inventoryPost(t, c, root+"preview", q, 200))
	if out.Token == "" || out.Expires <= time.Now().Unix() {
		t.Fatal("missing short-lived proof")
	}
	q.Preview = out.Token
	return q, out
}
func statementArchive(t *testing.T, c webClient, route string, q statementQuery) map[string][]byte {
	t.Helper()
	raw, response := c.call(t, "POST "+route+"export", accessJSON(q), 200)
	if response.Header.Get("Content-Type") != statementMIME || !strings.Contains(response.Header.Get("Content-Disposition"), ".xlsx") {
		t.Fatal("wrong download type")
	}
	file, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	settlementCheck(t, e)
	items := map[string][]byte{}
	for _, part := range file.File {
		r, e := part.Open()
		settlementCheck(t, e)
		doc, e := io.ReadAll(r)
		settlementCheck(t, e)
		r.Close()
		if bytes.Contains(doc, []byte("<f>")) || bytes.Contains(doc, []byte("TargetMode=")) || bytes.Contains(doc, []byte("externalLink")) {
			t.Fatal("executable document content")
		}
		if strings.HasPrefix(part.Name, "xl/worksheets/") && (!bytes.Contains(doc, []byte(`state="frozen"`)) || !bytes.Contains(doc, []byte("<autoFilter"))) {
			t.Fatal("missing freeze or filter")
		}
		if len(doc) < 10<<20 {
			parser := xml.NewDecoder(bytes.NewReader(doc))
			for {
				_, e := parser.Token()
				if e == io.EOF {
					break
				}
				if e != nil {
					t.Fatalf("invalid XML %s: %v", part.Name, e)
				}
			}
		}
		items[part.Name] = doc
	}
	if len(items["xl/styles.xml"]) < 100 || len(items["xl/workbook.xml"]) < 100 {
		t.Fatal("malformed workbook")
	}
	if os.Getenv("HOPAXIS_STATEMENT_EVIDENCE") == "1" {
		name := filepath.Join("../../bin/next-release/commerce", t.Name()+"-"+q.Type+".xlsx")
		settlementCheck(t, os.WriteFile(name, raw, 0600))
	}
	return items
}
func billingFixture(t *testing.T) *directSite {
	t.Helper()
	f := newCommissionSite(t)
	f.commissionPolicy(t, "repeat", 0, 5)
	f.buyOnline(t)
	seed := func(exec func(string, ...any) (sql.Result, error), id string) error {
		stamp := time.Now().Unix()
		_, e := exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,settled,transaction_id,checkout,qr) VALUES(?,?,?,?,?,1,100,'paid',?,?,?,?,?)", id, f.user, identity.Random(), "test-provider", "test", stamp, stamp, identity.Random(), "never-export-cashier", "never-export-qr")
		if e != nil {
			return e
		}
		return nil
	}
	if f.db.External() {
		db := fixtureInspector(t)
		for i := range 3 {
			id := "0000000000000000000000000000358" + fmt.Sprint(i)
			settlementCheck(t, seed(func(query string, args ...any) (sql.Result, error) {
				return db.ExecContext(t.Context(), fixtureBind(query), args...)
			}, id))
		}
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for i := range 130 {
			if e := commerceMove(tx, f.user, fmt.Sprintf("statement/%d", i), "adjust", "=SUM(A2:A10) & <tag>", -1); e != nil {
				return e
			}
		}
		if e := commerceMove(tx, f.sponsor, "statement/private", "adjust", "do-not-read-other-account", 5); e != nil {
			return e
		}
		if e := commerceMove(tx, f.user, "redeem/"+f.user+"/do-not-export-digest", "redeem", "@literal", 1); e != nil {
			return e
		}
		for i, currency := range []string{"JPY", "USDT", "USD"} {
			id := "0000000000000000000000000000358" + fmt.Sprint(i)
			if !f.db.External() {
				if err := seed(tx.Exec, id); err != nil {
					return err
				}
			}
			d := paymentDetail{Price: paymentPrice{Currency: currency, Cents: 100, Total: 100, Minor: 101, Precision: 2, Rate: "1"}, Delivery: "credited"}
			if currency == "JPY" {
				d.Price.Precision = 0
			}
			if currency == "USDT" {
				d.USDT = "1.123456789012345678"
				d.Price.Currency = "CNY"
			}
			if e := savePaymentDetail(tx, id, &d); e != nil {
				return e
			}
		}
		return nil
	}))
	return f
}
func TestCommerceStatementAmounts(t *testing.T) {
	f := billingFixture(t)
	personal := statementQuery{statementFilter: statementFilter{Account: f.user, Type: "all", Language: "en"}}
	query, preview := statementPreview(t, f.alice, customerStatement, personal)
	if preview.Count["payments"] != 4 || preview.Count["orders"] != 1 || preview.Count["ledger"] != 132 || preview.Count["commissions"] != 0 {
		t.Fatalf("unfiltered page counts %+v", preview.Count)
	}
	totals := map[string]string{}
	for _, v := range preview.Totals {
		if v.Type == "receipts" {
			totals[v.Currency] = v.Amount
		}
	}
	if totals["CNY"] != "1.10" || totals["USDT"] != "1.123456789012345678" || totals["USD"] != "1.01" || totals["JPY"] != "101" {
		t.Fatal("incorrect currency totals", totals)
	}
	files := statementArchive(t, f.alice, customerStatement, query)
	paid, ledger, grants := files["xl/worksheets/sheet2.xml"], files["xl/worksheets/sheet3.xml"], files["xl/worksheets/sheet4.xml"]
	if !bytes.Contains(paid, []byte("0000000000000000000000000000358")) || !bytes.Contains(paid, []byte("1.123456789012345678")) || bytes.Count(ledger, []byte("<row ")) != 133 || !bytes.Contains(ledger, []byte("=SUM(A2:A10) &amp; &lt;tag&gt;")) || !bytes.Contains(grants, []byte(f.plan)) {
		t.Fatal("missing exact cells, records or inline text")
	}
	for _, v := range files {
		for _, bad := range []string{"never-export", "do-not-read-other", "do-not-export-digest", f.sponsor} {
			if bytes.Contains(v, []byte(bad)) {
				t.Fatal("export leaked private material")
			}
		}
	}
	inventoryPost(t, f.alice, customerStatement+"export", query, 409)
	all := statementQuery{statementFilter: statementFilter{Type: "all"}}
	a, noFilter := statementPreview(t, f.admin, adminStatement, all)
	if noFilter.Count["commissions"] != 1 || noFilter.Count["ledger"] != 134 {
		t.Fatal("wrong global summary", noFilter.Count)
	}
	adminFiles := statementArchive(t, f.admin, adminStatement, a)
	if !bytes.Contains(adminFiles["xl/worksheets/sheet3.xml"], []byte("do-not-read-other-account")) {
		t.Fatal("missing authorized admin records")
	}
	byUser := statementQuery{statementFilter: statementFilter{Account: f.user, Type: "payments", Currency: "JPY", Kind: "test-provider", State: "paid", Language: "en"}}
	sel, filtered := statementPreview(t, f.admin, adminStatement, byUser)
	if len(filtered.Totals) != 1 || filtered.Totals[0].Amount != "101" {
		t.Fatal("currency filter")
	}
	statementArchive(t, f.admin, adminStatement, sel)
	q, empty := statementPreview(t, f.admin, adminStatement, statementQuery{statementFilter: statementFilter{Type: "orders", From: "1970-01-01", To: "1970-01-01"}})
	if empty.Count["orders"] != 0 {
		t.Fatal("empty filter returned records")
	}
	if bytes.Count(statementArchive(t, f.admin, adminStatement, q)["xl/worksheets/sheet2.xml"], []byte("<row ")) != 1 {
		t.Fatal("empty filters must preserve a header")
	}
}
func TestCommerceStatementPermissions(t *testing.T) {
	f := newDirectSite(t, true)
	personal := statementQuery{statementFilter: statementFilter{Account: f.user, Type: "ledger"}}
	inventoryPost(t, f.bob, customerStatement+"preview", personal, 401)
	inventoryPost(t, f.bob, adminStatement+"preview", personal, 401)
	q, _ := statementPreview(t, f.alice, customerStatement, personal)
	other := f.alice
	jar := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(jar, f.user))
	other.cookie = jar.Result().Cookies()[0]
	inventoryPost(t, other, customerStatement+"export", q, 409)
	changed := q
	changed.Type = "payments"
	inventoryPost(t, f.alice, customerStatement+"export", changed, 409)
	f.adjust(t, f.user, -20)
	inventoryPost(t, f.alice, customerStatement+"export", q, 409)
	q, _ = statementPreview(t, f.alice, customerStatement, personal)
	code := "billing/" + identity.Hash(q.Preview)
	proof, _ := f.portalAuth.lookup(code, false)
	proof.Expires = time.Now().Unix() - 1
	settlementCheck(t, f.portalAuth.issue(code, proof))
	inventoryPost(t, f.alice, customerStatement+"export", q, 409)
	q, _ = statementPreview(t, f.alice, customerStatement, personal)
	f.alice.call(t, "POST /portal/logout", "{}", 200)
	inventoryPost(t, f.alice, customerStatement+"export", q, 401)
	admin, _ := statementPreview(t, f.admin, adminStatement, personal)
	f.admin.call(t, "POST /logout", "{}", 200)
	inventoryPost(t, f.admin, adminStatement+"export", admin, 401)
}
func TestCommerceStatementLarge(t *testing.T) {
	if testing.Short() {
		t.Skip("large billing fixture")
	}
	f := newInventorySite(t)
	const count = 50000
	stamp := time.Now().Unix()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		stmt, e := tx.Prepare("INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at) VALUES(?,?,?,?,?,?,?)")
		if e != nil {
			return e
		}
		defer stmt.Close()
		for i := range count {
			if _, e = stmt.Exec(fmt.Sprintf("mass/%d", i), f.user, "adjust", 1, i+1, "=1+1", stamp); e != nil {
				return e
			}
		}
		return nil
	}))
	start := time.Now()
	q, view := statementPreview(t, f.admin, adminStatement, statementQuery{statementFilter: statementFilter{Account: f.user, Type: "ledger", Kind: "adjust", State: "income", Min: new(int64(1)), Max: new(int64(1))}})
	if view.Count["ledger"] != count || len(view.Totals) != 1 || view.Totals[0].Amount != "500.00" {
		t.Fatal(view)
	}
	sheets := statementArchive(t, f.admin, adminStatement, q)
	if n := bytes.Count(sheets["xl/worksheets/sheet2.xml"], []byte("<row ")); n != count+1 {
		t.Fatalf("lost rows %d", n)
	}
	t.Logf("%d rows / ¥500.00, preview and workbook validated in %s", count, time.Since(start).Round(time.Millisecond))
}
