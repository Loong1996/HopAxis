package control

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math/big"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/commerce/xlsx"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Each cursor streams its complete result in deterministic primary-key order.
// Details include the frozen collection price, never checkout URLs, QR data,
// merchant secrets, customer destinations, coupons or private payout fields.
const statementPayments = `SELECT o.id,o.account,o.provider,o.live,o.cents,o.state,o.created,coalesce(o.settled,0),coalesce(o.transaction_id,''),d.v FROM pay_orders o LEFT JOIN kv d ON d.k='payment/detail/' || o.id WHERE (?='' OR o.account=?) AND coalesce(nullif(o.settled,0),o.created)>=? AND coalesce(nullif(o.settled,0),o.created)<? ORDER BY o.rowid`
const statementLedger = `SELECT seq,account,ref,kind,delta,balance,note,at FROM commerce_ledger WHERE (?='' OR account=?) AND at>=? AND at<? ORDER BY seq`
const statementSubscriptions = `SELECT o.id,o.account,o.plan,o.service,o.kind,o.charged,o.expires,o.created,o.state,p.v,t.v FROM commerce_orders o LEFT JOIN kv p ON p.k='payment/order/' || o.id LEFT JOIN kv t ON t.k='commerce-term/' || o.id WHERE (?='' OR o.account=?) AND o.created>=? AND o.created<? ORDER BY o.rowid`
const statementAffiliate = `SELECT v FROM kv WHERE k LIKE 'commerce/commission/ledger/%' ORDER BY k`

type statementFilter struct {
	Account  string `json:"account"`
	Type     string `json:"type"`
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Currency string `json:"currency"`
	Language string `json:"language"`
	Min      *int64 `json:"min_cents,omitempty"`
	Max      *int64 `json:"max_cents,omitempty"`
}
type statementQuery struct {
	statementFilter
	Preview string `json:"preview,omitempty"`
}

var statementTypes = []string{"all", "payments", "ledger", "orders", "commissions"}
var filterToken = regexp.MustCompile(`^[a-z0-9_-]{1,48}$`)
var currencyToken = regexp.MustCompile(`^[A-Z]{3,8}$`)

func (q *statementFilter) period() (int64, int64, error) {
	if q.Type == "" {
		q.Type = "all"
	}
	if q.Language == "" {
		q.Language = "zh"
	}
	if !slices.Contains(statementTypes, q.Type) || q.Language != "en" && q.Language != "zh" || q.Kind != "" && !filterToken.MatchString(q.Kind) ||
		q.State != "" && !filterToken.MatchString(q.State) || q.Currency != "" && !currencyToken.MatchString(q.Currency) || q.Account != "" && !commerceKey.MatchString(q.Account) {
		return 0, 0, problem(422, "请核对导出内容、类型、状态、币种和账号")
	}
	if (q.Min != nil || q.Max != nil) && (q.Type != "orders" && q.Type != "ledger") {
		return 0, 0, problem(422, "人民币金额筛选仅适用于余额流水或订阅订单")
	}
	if q.Min != nil && (*q.Min < 0 || *q.Min > commerceMaxCents) || q.Max != nil && (*q.Max < 0 || *q.Max > commerceMaxCents) || q.Min != nil && q.Max != nil && *q.Min > *q.Max {
		return 0, 0, problem(422, "请核对人民币金额范围")
	}
	start, end := int64(0), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for i, s := range []string{q.From, q.To} {
		if s == "" {
			continue
		}
		day, e := time.Parse(time.DateOnly, s)
		if e != nil || day.Year() < 1970 {
			return 0, 0, problem(422, "导出日期须为有效 UTC 日期")
		}
		if i == 0 {
			start = day.Unix()
		} else {
			end = day.AddDate(0, 0, 1).Unix()
		}
	}
	if start >= end {
		return 0, 0, problem(422, "起始日不能晚于结束日")
	}
	return start, end, nil
}
func (q statementFilter) includes(account, kind, state, currency string, cents int64) bool {
	if q.Account != "" && account != q.Account || q.Kind != "" && q.Kind != kind || q.Currency != "" && q.Currency != currency {
		return false
	}
	if q.State != "" && q.State != state && !(state == "posted" && (q.State == "income" && cents > 0 || q.State == "expense" && cents < 0 || q.State == "zero" && cents == 0)) {
		return false
	}
	if cents < 0 {
		cents = -cents
	}
	return (q.Min == nil || cents >= *q.Min) && (q.Max == nil || cents <= *q.Max)
}

type statementRow struct {
	Section string      `json:"s"`
	Cells   []xlsx.Cell `json:"c,omitempty"`
}
type statementTotal struct {
	Type      string `json:"type"`
	Currency  string `json:"currency"`
	Precision int    `json:"precision"`
	Amount    string `json:"amount"`
	Count     int64  `json:"count"`
	value     *big.Rat
}
type statementSummary struct {
	Filter  statementFilter  `json:"filter"`
	Count   map[string]int64 `json:"count"`
	Totals  []statementTotal `json:"totals"`
	Token   string           `json:"preview,omitempty"`
	Expires int64            `json:"expires,omitempty"`
}
type statementBuilder struct {
	statementSummary
	current    string
	start, end int64
	admin      bool
	sums       map[string]*statementTotal
	out        *json.Encoder
}

func (b *statementBuilder) sum(name, currency string, precision int, amount *big.Rat) {
	key := name + "/" + currency
	row := b.sums[key]
	if row == nil {
		row = &statementTotal{Type: name, Currency: currency, value: new(big.Rat)}
		b.sums[key] = row
	}
	row.Count++
	row.Precision = max(precision, row.Precision)
	row.value.Add(row.value, amount)
}
func (b *statementBuilder) emit(cells ...xlsx.Cell) error {
	b.Count[b.current]++
	return b.out.Encode(statementRow{Section: b.current, Cells: cells})
}
func statementTime(v int64) xlsx.Cell {
	if v <= 0 {
		return xlsx.Text("")
	}
	return xlsx.Text(time.Unix(v, 0).UTC().Format(time.DateTime))
}
func centsCell(cents int64) xlsx.Cell { return xlsx.Amount(big.NewRat(cents, 100).FloatString(2), 2) }
func intCell(n int64) xlsx.Cell       { return xlsx.Amount(strconv.FormatInt(n, 10), 0) }
func statementRef(raw string) string {
	// Never expose full ledger references containing a code verifier,
	// customer id, private note or gateway request fingerprint.
	kind, value, ok := strings.Cut(raw, "/")
	if !ok {
		return ""
	}
	switch kind {
	case "payment":
		_, v, ok := strings.Cut(value, "/")
		if ok && commerceKey.MatchString(v) {
			return v
		}
	case "order", "refund", "commission", "withdraw", "release", "commission-transfer":
		if commerceKey.MatchString(value) {
			return value
		}
	}
	return ""
}
func (b *statementBuilder) payment(rows *sql.Rows) error {
	var id, user, provider, state, transaction string
	var live bool
	var cents, created, settled int64
	var raw []byte
	if e := rows.Scan(&id, &user, &provider, &live, &cents, &state, &created, &settled, &transaction, &raw); e != nil {
		return e
	}
	d := paymentDetail{Price: paymentPrice{Cents: cents, Total: cents, Minor: cents, Currency: "CNY", Precision: 2, Rate: "1"}}
	if len(raw) > 0 {
		if e := json.Unmarshal(raw, &d); e != nil {
			return e
		}
	}
	if d.Price.Cents != cents || d.Price.Minor < 1 || d.Price.Precision < 0 || d.Price.Precision > 2 {
		return errors.New("支付订单快照错误")
	}
	currency, n, precision, e := receiptAmount(d)
	if e != nil {
		return e
	}
	if !b.Filter.includes(user, provider, state, currency, cents) {
		return nil
	}
	real := live && state == "paid"
	if real {
		b.sum("receipts", currency, precision, n)
	}
	business, kind := "", "topup"
	if d.Business != nil {
		business, kind = d.Business.Order, "subscription"
	}
	mode := "sandbox"
	if live {
		mode = "live"
	}
	if !b.admin {
		transaction = ""
	}
	amount := n.FloatString(precision)
	t := xlsx.Text
	return b.emit(t(id), t(user), t(kind), t(provider), t(mode), t(state), t(d.Delivery), statementTime(created), statementTime(settled), t(currency), xlsx.Amount(amount, precision), t(amount), centsCell(d.Price.Cents), centsCell(d.Price.Fee), t(d.Price.Rate), t(business), t(transaction))
}
func (b *statementBuilder) ledger(rows *sql.Rows) error {
	var seq, delta, balance, at int64
	var user, ref, kind, note string
	if e := rows.Scan(&seq, &user, &ref, &kind, &delta, &balance, &note, &at); e != nil {
		return e
	}
	if !b.Filter.includes(user, kind, "posted", "CNY", delta) {
		return nil
	}
	if delta > 0 {
		b.sum("balance_in", "CNY", 2, big.NewRat(delta, 100))
	} else if delta < 0 {
		b.sum("balance_out", "CNY", 2, big.NewRat(-delta, 100))
	}
	t := xlsx.Text
	related := statementRef(ref)
	if !b.admin && kind == "commission" && related != "" {
		related = identity.Hash("commission/" + user + "/" + related)[:20]
	}
	return b.emit(t(strconv.FormatInt(seq, 10)), t(user), t(kind), t("posted"), statementTime(at), t("CNY"), centsCell(delta), centsCell(balance), t(related), t(note))
}
func (b *statementBuilder) order(rows *sql.Rows, plans map[string]string) error {
	var id, user, plan, service, kind, state string
	var charged, expires, created int64
	var payment, term []byte
	if e := rows.Scan(&id, &user, &plan, &service, &kind, &charged, &expires, &created, &state, &payment, &term); e != nil {
		return e
	}
	if !b.Filter.includes(user, kind, state, "CNY", charged) {
		return nil
	}
	var pay string
	var detail commerceTerm
	if len(payment) != 0 {
		if e := json.Unmarshal(payment, &pay); e != nil {
			return e
		}
	}
	if len(term) != 0 {
		if e := json.Unmarshal(term, &detail); e != nil {
			return e
		}
	}
	if !b.admin && service != "" {
		service = "sub-" + identity.Hash("subscription/" + user + "/" + service)[:20]
	}
	if state == "completed" {
		b.sum("order_value", "CNY", 2, big.NewRat(charged, 100))
	}
	t := xlsx.Text
	return b.emit(t(id), t(user), t(plan), t(plans[plan]), t(kind), t(state), statementTime(created), statementTime(expires), t("CNY"), centsCell(charged), t(pay), t(service), intCell(int64(detail.PeriodDays)), intCell(int64(detail.Quantity)), centsCell(detail.UnitPrice))
}
func (b *statementBuilder) commission(rows *sql.Rows) error {
	var raw []byte
	if e := rows.Scan(&raw); e != nil {
		return e
	}
	var move commissionMove
	if e := json.Unmarshal(raw, &move); e != nil {
		return e
	}
	if move.Created < b.start || move.Created >= b.end || !b.Filter.includes(move.Account, move.Action, "posted", "CNY", move.Amount) {
		return nil
	}
	order := move.Order
	if !b.admin && order != "" {
		order = identity.Hash("commission/" + move.Account + "/" + order)[:20]
	}
	if move.Action == "earn" || move.Action == "reverse" {
		b.sum("commission_"+move.Action, "CNY", 2, big.NewRat(move.Amount, 100))
	}
	t := xlsx.Text
	return b.emit(t(strconv.FormatInt(move.ID, 10)), t(move.Account), t(move.Action), t("posted"), statementTime(move.Created), t("CNY"), centsCell(move.Amount), centsCell(move.Available), centsCell(move.Pending), centsCell(move.Reserved), centsCell(move.After.Available), t(order), t(move.Payout))
}
func (b *statementBuilder) read(ctx context.Context, tx *sql.Tx, section string) error {
	b.current = section
	b.Count[section] = 0
	if e := b.out.Encode(statementRow{Section: section}); e != nil {
		return e
	}
	name := map[string]string{"payments": statementPayments, "ledger": statementLedger, "orders": statementSubscriptions, "commissions": statementAffiliate}[section]
	args := []any{b.Filter.Account, b.Filter.Account, b.start, b.end}
	if section == "commissions" {
		args = nil
	}
	plans := map[string]string{}
	if section == "orders" {
		rows, e := tx.QueryContext(ctx, "SELECT id,enabled,body FROM commerce_plans ORDER BY id")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var enabled bool
			var raw []byte
			if e = rows.Scan(&id, &enabled, &raw); e != nil {
				return e
			}
			var value struct {
				Name string `json:"name"`
			}
			if e = json.Unmarshal(raw, &value); e != nil {
				return e
			}
			plans[id] = value.Name
		}
		if e = rows.Err(); e != nil {
			return e
		}
	}
	rows, e := tx.QueryContext(ctx, name, args...)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		switch section {
		case "payments":
			e = b.payment(rows)
		case "ledger":
			e = b.ledger(rows)
		case "orders":
			e = b.order(rows, plans)
		case "commissions":
			e = b.commission(rows)
		}
		if e != nil {
			return e
		}
	}
	return rows.Err()
}

// SQLite exports use their own read-only WAL snapshot. An external primary
// stays on its pinned session with a repeatable-read, read-only transaction.
// The workbook is compressed only after releasing the database.
func (s *Server) statementSnapshot(ctx context.Context, filter statementFilter, admin bool, out io.Writer) (statementSummary, string, error) {
	var blank statementSummary
	start, end, e := filter.period()
	if e != nil {
		return blank, "", e
	}
	db := s.db.DB
	options := &sql.TxOptions{ReadOnly: true}
	if !s.db.External() {
		path, e := filepath.Abs(filepath.Join(s.options.DataDir, "controller.db"))
		if e != nil {
			return blank, "", e
		}
		u := url.URL{Scheme: "file", Path: path}
		db, e = sql.Open("sqlite", u.String()+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)")
		if e != nil {
			return blank, "", e
		}
		defer db.Close()
	} else {
		options.Isolation = sql.LevelRepeatableRead
	}
	tx, e := db.BeginTx(ctx, options)
	if e != nil {
		return blank, "", e
	}
	defer tx.Rollback()
	h := sha256.New()
	sink := bufio.NewWriterSize(io.MultiWriter(out, h), 64*1024)
	b := statementBuilder{statementSummary: statementSummary{Filter: filter, Count: map[string]int64{}, Totals: []statementTotal{}}, start: start, end: end, admin: admin, sums: map[string]*statementTotal{}, out: json.NewEncoder(sink)}
	for _, section := range statementTypes[1:] {
		if filter.Type == "all" || filter.Type == section {
			if e = b.read(ctx, tx, section); e != nil {
				return blank, "", e
			}
		}
	}
	if e = sink.Flush(); e != nil {
		return blank, "", e
	}
	if e = tx.Commit(); e != nil {
		return blank, "", e
	}
	for _, key := range slices.Sorted(maps.Keys(b.sums)) {
		n := b.sums[key]
		n.Amount = n.value.FloatString(n.Precision)
		b.Totals = append(b.Totals, *n)
	}
	digest := paymentFingerprint([]any{b.statementSummary, hex.EncodeToString(h.Sum(nil))})
	return b.statementSummary, digest, nil
}
