package control

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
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
func downloadStatement(t *testing.T, c webClient, route string, q statementQuery) []byte {
	t.Helper()
	raw, response := c.call(t, "POST "+route+"export", accessJSON(q), 200)
	if response.Header.Get("Content-Type") != statementMIME || !strings.Contains(response.Header.Get("Content-Disposition"), ".xlsx") {
		t.Fatal("wrong download type")
	}
	if os.Getenv("HOPAXIS_STATEMENT_EVIDENCE") == "1" {
		name := filepath.Join("../../bin/next-release/commerce", t.Name()+"-"+q.Type+".xlsx")
		settlementCheck(t, os.WriteFile(name, raw, 0600))
	}
	return raw
}
func statementArchive(t *testing.T, c webClient, route string, q statementQuery) map[string][]byte {
	t.Helper()
	raw := downloadStatement(t, c, route, q)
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
	// The generic console client times out after 15s. This route has a 4m
	// generation budget (5m including writes). Use the former as an upper
	// bound even with the race detector, only for these two requests.
	client := f.admin
	client.http = &http.Client{Transport: client.http.Transport, Timeout: 4 * time.Minute}
	stop := make(chan struct{})
	peakResult := make(chan uint64)
	defer close(stop)
	runtime.GC()
	baseline := statementHeap()
	go func() {
		peak := baseline
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				peak = max(peak, statementHeap())
			case peakResult <- peak:
				return
			}
		}
	}()
	start := time.Now()
	q, view := statementPreview(t, client, adminStatement, statementQuery{statementFilter: statementFilter{Account: f.user, Type: "ledger", Kind: "adjust", State: "income", Min: new(int64(1)), Max: new(int64(1))}})
	preview := time.Since(start)
	if view.Count["ledger"] != count || len(view.Totals) != 1 || view.Totals[0].Amount != "500.00" {
		t.Fatal(view)
	}
	raw := downloadStatement(t, client, adminStatement, q)
	elapsed := time.Since(start)
	peak := max(<-peakResult, statementHeap())
	t.Logf("%d rows / ¥500.00. Preview %s, export %s, HTTP total %s, XLSX %d bytes. Sampled Go heap including local client, baseline %.2f MiB, peak %.2f MiB (+%.2f MiB)", count, preview.Round(time.Millisecond), (elapsed - preview).Round(time.Millisecond), elapsed.Round(time.Millisecond), len(raw), float64(baseline)/(1<<20), float64(peak)/(1<<20), float64(peak-baseline)/(1<<20))
	// Stream the tall worksheet instead of retaining a second expanded copy
	// in the test process. The bounded cells in this fixture fit in 64 KiB.
	archive, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	settlementCheck(t, e)
	sheet, e := archive.Open("xl/worksheets/sheet2.xml")
	settlementCheck(t, e)
	defer sheet.Close()
	reader := bufio.NewReaderSize(sheet, 64<<10)
	var rows, literals int
	var frozen, filters bool
	for {
		tag, err := reader.ReadSlice('>')
		if err == io.EOF && len(tag) == 0 {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case bytes.HasPrefix(tag, []byte("<row ")):
			rows++
		case bytes.HasPrefix(tag, []byte("=1+1</t>")):
			literals++
		case bytes.HasPrefix(tag, []byte("<f>")) || bytes.HasPrefix(tag, []byte("<f ")):
			t.Fatal("untrusted text became a formula")
		case bytes.Contains(tag, []byte(`state="frozen"`)):
			frozen = true
		case bytes.HasPrefix(tag, []byte("<autoFilter ")):
			filters = true
		}
	}
	if rows != count+1 || literals != count || !frozen || !filters {
		t.Fatalf("invalid workbook rows=%d literals=%d frozen=%t filters=%t", rows, literals, frozen, filters)
	}
	t.Logf("Preview, export and streamed validation in %s", time.Since(start).Round(time.Millisecond))
}

func statementHeap() uint64 {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples)
	return samples[0].Value.Uint64()
}

type statementProbe func([]byte) (int, error)

func (f statementProbe) Write(p []byte) (int, error) { return f(p) }

func TestCommerceStatementWALSnapshot(t *testing.T) {
	f := newInventorySite(t)
	if f.db.External() {
		t.Skip("SQLite WAL only")
	}
	const count = 1000
	now := time.Now().Unix()
	const insert = "INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at) VALUES(?,?,?,?,?,?,?)"
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for i := range count {
			if _, err := tx.Exec(insert, fmt.Sprintf("wal/%d", i), f.user, "adjust", 1, i+1, "test", now); err != nil {
				return err
			}
		}
		return nil
	}))
	// Trigger an independent write while reading the first buffered block,
	// before the rest of the ledger has been scanned. The snapshot should
	// exclude this row, while the next request should include it.
	var emitted int
	var latency time.Duration
	probe := statementProbe(func(p []byte) (int, error) {
		if emitted == 0 {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			begin := time.Now()
			if _, err := f.db.ExecContext(ctx, insert, "wal/new", f.user, "adjust", 1, count+1, "new", now); err != nil {
				return 0, err
			}
			latency = time.Since(begin)
		}
		emitted++
		return len(p), nil
	})
	// Exclude the existing account-opening credit from this synthetic batch.
	filter := statementFilter{Type: "ledger", Account: f.user, Kind: "adjust", Min: new(int64(1)), Max: new(int64(1))}
	first, digest, err := f.statementSnapshot(t.Context(), filter, true, probe)
	settlementCheck(t, err)
	next, updated, err := f.statementSnapshot(t.Context(), filter, true, io.Discard)
	settlementCheck(t, err)
	if emitted < 2 || first.Count["ledger"] != count || next.Count["ledger"] != count+1 || digest == updated {
		t.Fatal("inconsistent independent read snapshot", emitted, first.Count, next.Count)
	}
	t.Logf("Concurrent ledger insert in %s, reader saw %d rows, fresh snapshot saw %d", latency.Round(time.Microsecond), count, count+1)
}
