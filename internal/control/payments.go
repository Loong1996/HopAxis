package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	qrcode "github.com/skip2/go-qrcode"
)

const paymentSchema = `
CREATE TABLE IF NOT EXISTS pay_orders(
 id TEXT PRIMARY KEY, account TEXT NOT NULL REFERENCES commerce_accounts(id),
 request TEXT NOT NULL, provider TEXT NOT NULL, merchant TEXT NOT NULL,
 live INTEGER NOT NULL, cents INTEGER NOT NULL CHECK(cents>0),
 state TEXT NOT NULL, created INTEGER NOT NULL, settled INTEGER,
 reference TEXT NOT NULL DEFAULT '', checkout TEXT NOT NULL DEFAULT '', qr TEXT NOT NULL DEFAULT '',
 transaction_id TEXT, UNIQUE(account,request), UNIQUE(provider,transaction_id));
CREATE INDEX IF NOT EXISTS pay_by_account ON pay_orders(account,created);
CREATE INDEX IF NOT EXISTS pay_by_date ON pay_orders(created);
`

type paymentSettings struct {
	Vault    map[string]string        `json:"vault,omitempty"`
	Rules    paymentRules             `json:"rules"`
	Routes   map[string]string        `json:"routes,omitempty"`
	Revision int64                    `json:"revision"`
	Terms    map[string]paymentTariff `json:"terms,omitempty"`
	Direct   bool                     `json:"direct"`
	Min      int64                    `json:"min_cents"`
	Max      int64                    `json:"max_cents"`
	// Pin the entire channel identity, including its mode, when enabling it.
	Active      map[string]string `json:"active"`
	Inline      map[string]string `json:"inline,omitempty"`
	AlertPaid   bool              `json:"alert_paid"`
	AlertFailed bool              `json:"alert_failed"`
}
type paymentChannel struct {
	Button     string        `json:"button,omitempty"`
	Merchant   string        `json:"merchant,omitempty"`
	Local      bool          `json:"local,omitempty"`
	Bridge     bool          `json:"bridge,omitempty"`
	CID        string        `json:"cid,omitempty"`
	Tariff     paymentTariff `json:"tariff"`
	Options    []string      `json:"options,omitempty"`
	Currencies []string      `json:"currencies,omitempty"`
	CanQuery   bool          `json:"can_query,omitempty"`
	Inline     bool          `json:"inline,omitempty"`
	CanInline  bool          `json:"can_inline,omitempty"`
	Kind       string        `json:"kind"`
	Live       bool          `json:"live"`
	Enabled    bool          `json:"enabled"`
	Hook       string        `json:"hook,omitempty"`
	Network    string        `json:"network,omitempty"`
}

// GMPay stores an expiring hosted link or a v2 inline quote in checkout.
// The separate reference remains available for settlement after checkout is cleared.
type paymentQuote struct {
	Trade   string `json:"trade,omitempty"`
	Version int    `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`
	Address string `json:"address,omitempty"`
	USDT    string `json:"usdt"`
	Expires int64  `json:"expires"`
}
type paymentOrder struct {
	CloseAt      *int64        `json:"close_at,omitempty"`
	Price        *paymentPrice `json:"price,omitempty"`
	Subscription string        `json:"subscription,omitempty"`
	PlanName     string        `json:"plan_name,omitempty"`
	Delivery     string        `json:"delivery,omitempty"`
	Failure      string        `json:"failure,omitempty"`
	Revision     int64         `json:"revision"`
	Archived     bool          `json:"archived,omitempty"`
	Probe        string        `json:"probe,omitempty"`
	LastProbe    int64         `json:"last_probe,omitempty"`
	NextProbe    int64         `json:"next_probe,omitempty"`
	CanQuery     bool          `json:"can_query,omitempty"`
	Address      string        `json:"address,omitempty"`
	ID           string        `json:"id"`
	Provider     string        `json:"provider"`
	Live         bool          `json:"live"`
	Cents        int64         `json:"cents"`
	Status       string        `json:"status"`
	Created      int64         `json:"created"`
	Settled      int64         `json:"settled,omitempty"`
	Account      string        `json:"account,omitempty"`
	URL          string        `json:"url,omitempty"`
	QR           bool          `json:"qr,omitempty"`
	Transaction  string        `json:"transaction,omitempty"`
	Network      string        `json:"network,omitempty"`
	USDT         string        `json:"usdt,omitempty"`
	Expires      int64         `json:"expires,omitempty"`
}
type paymentServer struct {
	*Server
	gateways map[string]payments.Gateway
	changes  sync.Mutex
	panel    atomic.Pointer[merchantSnapshot]
	invalid  bool
	alerts   paymentAlerts
}

func init() {
	register(module{App: "payments", Schema: paymentSchema, Run: runPaymentRecovery, Routes: func(s *Server, mux *http.ServeMux) {
		p := &paymentServer{Server: s}
		if path := os.Getenv("HOPAXIS_PAYMENT_FILE"); path != "" {
			f, err := os.Open(path)
			if err == nil {
				defer f.Close()
				var info os.FileInfo
				if info, err = f.Stat(); err == nil && (!info.Mode().IsRegular() || info.Size() > 256<<10) {
					err = errors.New("支付凭据文件无效")
				}
				if err == nil {
					p.gateways, err = payments.Load(f)
				}
			}
			p.invalid = err != nil
		}
		p.restoreMerchants()
		s.payRuntime.mu.Lock()
		s.payRuntime.server = p
		s.payRuntime.mu.Unlock()
		p.routes(mux)
	}})
}

func (p *paymentServer) routes(m *http.ServeMux) {
	p.recoveryRoutes(m)
	p.merchantRoutes(m)
	p.adminRoute(m, "GET /payments", func(r *http.Request) (any, error) { return p.paymentPage(r, true) })
	p.adminRoute(m, "POST /payments/settings", p.configure)
	m.HandleFunc("GET /api/v2/pay", func(w http.ResponseWriter, r *http.Request) {
		v, e := p.paymentPage(r, false)
		write(w, v, e)
	})
	for verb, path := range map[string]string{"create": "POST /api/v2/pay", "capture": "POST /api/v2/pay/orders/{id}/confirm"} {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			user, e := commercePrincipal(p.db, r)
			if e != nil {
				write(w, nil, e)
				return
			}
			if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
				write(w, nil, problem(415, "请提交 JSON"))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			if verb == "create" {
				v, e := p.create(user, r)
				write(w, v, e)
			} else {
				var empty *struct{}
				if err := decode(r, &empty); err != nil || empty == nil {
					write(w, nil, problem(400, "无效请求"))
					return
				}
				write(w, nil, p.capture(user, r))
			}
		})
	}
	m.HandleFunc("POST /api/v2/pay/preview", p.previewCheckout)
	m.HandleFunc("POST /api/v2/pay/orders/{id}/cancel", p.cancelCustomer)
	m.HandleFunc("GET /api/v2/pay/orders/{id}/qr", p.qr)
	m.HandleFunc("POST /api/v2/pay/hook/{provider}", p.hook)
	m.HandleFunc("GET /api/v2/pay/hook/{provider}", p.hook)
}

func paymentConfig(db persist.DB) (paymentSettings, error) {
	c := paymentSettings{Min: 100, Max: 100000, Revision: 1, Rules: paymentRules{RechargeMinutes: 30}}
	e := persist.Load(db, "payment-config", &c)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return c, e
}
func (p *paymentServer) configure(r *http.Request) (any, error) {
	if !p.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可授权收款")
	}
	p.changes.Lock()
	defer p.changes.Unlock()
	gateways := p.providers()
	var input struct {
		Rules       *paymentRules            `json:"rules"`
		Routes      map[string]string        `json:"routes"`
		Revision    *int64                   `json:"revision"`
		Direct      *bool                    `json:"direct"`
		Terms       map[string]paymentTariff `json:"terms"`
		Min         int64                    `json:"min_cents"`
		Max         int64                    `json:"max_cents"`
		Enabled     []string                 `json:"enabled"`
		Inline      []string                 `json:"inline"`
		AlertPaid   *bool                    `json:"alert_paid"`
		AlertFailed *bool                    `json:"alert_failed"`
	}
	if e := decode(r, &input); e != nil {
		return nil, e
	}
	if input.Min < 1 || input.Max < input.Min || input.Max > 100000000 {
		return nil, problem(422, "单笔范围须在 0.01 至 1,000,000 元内")
	}
	settings := paymentSettings{Min: input.Min, Max: input.Max, Active: map[string]string{}}
	for _, kind := range input.Enabled {
		g, ok := gateways[kind]
		if !ok {
			return nil, problem(422, "未加载该支付渠道凭据")
		}
		settings.Active[kind] = g.Identity()
	}
	settings.Inline = map[string]string{}
	for _, kind := range input.Inline {
		if settings.Active[kind] == "" || !gateways[kind].CanInline() {
			return nil, problem(422, "站内展示仅适用于已启用且支持地址核验的 GMPay v2 网络")
		}
		settings.Inline[kind] = settings.Active[kind]
	}
	sort.Strings(input.Enabled)
	err := p.db.Update(func(tx *sql.Tx) error {
		previous, err := paymentConfig(tx)
		if err != nil {
			return err
		}
		if input.Revision != nil && *input.Revision != previous.Revision {
			return problem(409, "支付设置已变更，请刷新")
		}
		if input.Revision == nil && len(previous.Vault) > 0 {
			return problem(409, "面板商户须先刷新核对渠道后再授权")
		}
		settings.Vault, settings.Rules, settings.Routes = previous.Vault, previous.Rules, previous.Routes
		if input.Rules != nil {
			if !input.Rules.valid() {
				return problem(422, "请核对商品名称、待付款上限和充值时限")
			}
			settings.Rules = *input.Rules
		}
		if input.Routes != nil {
			settings.Routes = map[string]string{}
			for button, kind := range input.Routes {
				if button == "" || settings.Active[kind] == "" || paymentButton(gateways[kind]) != button {
					return problem(422, "支付按钮须指向已启用且方式匹配的渠道")
				}
				settings.Routes[button] = settings.Active[kind]
			}
		}
		settings.Revision = previous.Revision + 1
		settings.Direct = previous.Direct
		if input.Direct != nil {
			settings.Direct = *input.Direct
		}
		settings.Terms = previous.Terms
		if settings.Terms == nil {
			settings.Terms = map[string]paymentTariff{}
		}
		for kind, tariff := range input.Terms {
			g, ok := gateways[kind]
			if !ok {
				return problem(422, "未加载该支付渠道凭据")
			}
			if tariff.Recovery && !paymentCanQuery(g) {
				return problem(422, "该商户没有受信查单接口")
			}
			if err := tariff.validate(kind); err != nil {
				return err
			}
			settings.Terms[g.Identity()] = tariff
		}
		// Legacy clients omit the new settings. Never carry an opt-in to a new merchant.
		if input.Inline == nil {
			for kind, identity := range previous.Inline {
				if settings.Active[kind] == identity && gateways[kind].CanInline() {
					settings.Inline[kind] = identity
				}
			}
		}
		settings.AlertPaid, settings.AlertFailed = previous.AlertPaid, previous.AlertFailed
		if input.AlertPaid != nil {
			settings.AlertPaid = *input.AlertPaid
		}
		if input.AlertFailed != nil {
			settings.AlertFailed = *input.AlertFailed
		}
		if err := persist.Save(tx, "payment-config", settings); err != nil {
			return err
		}
		var inline []string
		for _, kind := range input.Enabled {
			if settings.Inline[kind] != "" {
				inline = append(inline, kind)
			}
		}
		return audit(tx, "admin", "payment_settings", fmt.Sprintf("%v inline=%v paid=%t failed=%t", input.Enabled, inline, settings.AlertPaid, settings.AlertFailed))
	})
	if err == nil {
		p.alerts.mu.Lock()
		p.alerts.loaded = false
		p.alerts.mu.Unlock()
	}
	return nil, err
}

// Customer authorization, order state and frozen checkout details must be
// read from a single snapshot, including when a provider just called back.
func (p *paymentServer) paymentPage(r *http.Request, admin bool) (any, error) {
	var out any
	err := p.db.Update(func(tx *sql.Tx) error {
		var e error
		var user string
		if !admin {
			user, e = commercePrincipal(tx, r)
			if e != nil {
				return e
			}
		}
		out, e = p.paymentRows(tx, user, r.URL.Query())
		return e
	})
	return out, err
}

func (p *paymentServer) paymentRows(db persist.DB, user string, q url.Values) (any, error) {
	id, before := q.Get("id"), q.Get("before")
	if len(q["id"]) > 1 || len(q["before"]) > 1 || id != "" && !commerceKey.MatchString(id) ||
		before != "" && (!commerceKey.MatchString(before) || id != "" || user != "") {
		return nil, problem(422, "请核对订单编号或分页位置")
	}
	until, seq := int64(math.MaxInt64), int64(math.MaxInt64)
	if before != "" {
		e := db.QueryRow("SELECT created,rowid FROM pay_orders WHERE id=? AND (?='' OR account=?)", before, user, user).Scan(&until, &seq)
		if errors.Is(e, sql.ErrNoRows) {
			return nil, problem(409, "分页位置已变化，请返回最新订单")
		}
		if e != nil {
			return nil, e
		}
	}
	settings, e := paymentConfig(db)
	if e != nil {
		return nil, e
	}
	gateways := p.providers()
	channels := []paymentChannel{}
	for kind, g := range gateways {
		channel := paymentChannel{Kind: kind, Enabled: settings.Active[kind] == g.Identity(), Live: g.Live, Network: g.USDTNetwork()}
		channel.Button = paymentButton(g)
		if user == "" {
			channel.Local = settings.Vault[kind] != ""
			channel.Bridge = g.Bridge
			channel.CID = g.CID
			channel.Merchant = maskedMerchant(g.Merchant)
			channel.Options = channelScenes(kind)
			channel.CanQuery = paymentCanQuery(g)
			channel.Currencies = payments.Currencies(kind)
			channel.CanInline = g.CanInline()
			channel.Hook = g.Origin + "/api/v2/pay/hook/" + kind
		} else if !settings.available(g) {
			continue
		}
		channel.Inline = channel.Enabled && g.CanInline() && settings.Inline[kind] == g.Identity()
		channel.Tariff = settings.Terms[g.Identity()]
		if err := channel.Tariff.validate(kind); err != nil {
			return nil, err
		}
		channels = append(channels, channel)
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].Kind < channels[j].Kind })
	rows, e := db.Query("SELECT id,provider,live,cents,state,created,coalesce(settled,0),account,checkout,qr<>'',coalesce(transaction_id,''),merchant FROM pay_orders WHERE (?='' OR account=?) AND (?='' OR id=?) AND (created<? OR (created=? AND rowid<?)) ORDER BY created DESC, rowid DESC LIMIT 101", user, user, id, id, until, until, seq)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	orders := []paymentOrder{}
	identities := map[string]string{}
	for rows.Next() {
		var o paymentOrder
		var identity string
		if e = rows.Scan(&o.ID, &o.Provider, &o.Live, &o.Cents, &o.Status, &o.Created, &o.Settled, &o.Account, &o.URL, &o.QR, &o.Transaction, &identity); e != nil {
			return nil, e
		}
		identities[o.ID] = identity
		if user != "" {
			o.Account, o.Transaction = "", ""
		}
		o.Network = (payments.Gateway{Kind: o.Provider}).USDTNetwork()
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var next string
	if len(orders) > 100 {
		orders = orders[:100]
		next = orders[len(orders)-1].ID
	}
	visible := orders[:0]
	for _, o := range orders {
		d, err := loadPaymentDetail(db, o.ID, o.Cents)
		if err != nil {
			return nil, err
		}
		if user != "" && d.Archived {
			continue
		}
		o.Price, o.Delivery, o.Failure, o.Revision, o.Archived = &d.Price, d.Delivery, d.Failure, d.Revision, d.Archived
		if d.Business != nil {
			o.Subscription, o.PlanName = d.Business.Order, d.Business.Plan.Name
		}
		g, known := gateways[o.Provider]
		identity := identities[o.ID]
		now := time.Now().Unix()
		o.CanQuery = known && paymentCanQuery(g) && g.Identity() == identity && g.Live == o.Live && o.Settled == 0 && o.Status != "creating" && o.Status != "historical" && inRecoveryWindow(o.Created, now)
		if o.Status == "pending" {
			o.CloseAt = new(d.deadline(o.Created))
		}
		o.presentCheckout(user != "", d, settings, g, identity, now)
		if user == "" {
			o.Probe, o.LastProbe, o.NextProbe = d.ProbeState, d.LastProbe, d.Next
		}
		visible = append(visible, o)
	}
	result := map[string]any{"channels": channels, "orders": visible, "direct": settings.Direct, "revision": settings.Revision, "min_cents": settings.Min, "max_cents": settings.Max}
	if user == "" {
		if next != "" {
			result["next"] = next
		}
		result["invalid"] = p.invalid || p.vaultInvalid()
		var unavailable []string
		for kind := range settings.Vault {
			if _, ok := gateways[kind]; !ok {
				unavailable = append(unavailable, kind)
			}
		}
		sort.Strings(unavailable)
		result["unavailable"] = unavailable
		result["rules"] = settings.Rules
		routes := map[string]string{}
		for k, g := range gateways {
			if b := paymentButton(g); b != "" && settings.Routes[b] == g.Identity() {
				routes[b] = k
			}
		}
		result["routes"] = routes
		result["alert_paid"], result["alert_failed"] = settings.AlertPaid, settings.AlertFailed
	} else {
		result["account"] = user
	}
	return result, rows.Err()
}

func (p *paymentServer) qr(w http.ResponseWriter, r *http.Request) {
	var code string
	e := p.db.Update(func(tx *sql.Tx) error {
		user, err := commercePrincipal(tx, r)
		if err != nil {
			return err
		}
		row, d, err := readPayment(tx, r.PathValue("id"))
		if err != nil || row.Account != user || row.State != "pending" || d.Archived {
			return sql.ErrNoRows
		}
		var checkout string
		if err = tx.QueryRow("SELECT qr,checkout FROM pay_orders WHERE id=? AND account=? AND state='pending'", row.ID, user).Scan(&code, &checkout); err != nil {
			return err
		}
		cfg, err := paymentConfig(tx)
		if err != nil {
			return err
		}
		g := p.providers()[row.Provider]
		o := paymentOrder{ID: row.ID, Provider: row.Provider, Created: row.Created, Status: row.State, Network: g.USDTNetwork(), URL: checkout, QR: code != "", Live: row.Live}
		o.presentCheckout(true, d, cfg, g, row.Merchant, time.Now().Unix())
		if !o.QR {
			return sql.ErrNoRows
		}
		if o.Network != "" {
			code = o.Address
		}
		if code == "" {
			return sql.ErrNoRows
		}
		return nil
	})
	if e != nil {
		write(w, nil, e)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	raw, e := qrcode.Encode(code, qrcode.Medium, 256)
	if e != nil {
		write(w, nil, problem(500, "二维码生成失败"))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(raw)
}

// Every signed callback takes the same settlement path. The charge reference,
// payment identifier, state transition, ledger entry and audit are atomic.
func (p *paymentServer) settle(g payments.Gateway, r payments.Receipt) error {
	paid, direct := false, false
	err := p.db.Update(func(tx *sql.Tx) error {
		var merchant, account, kind, ref, state, transaction string
		var cents, created int64
		var live bool
		e := tx.QueryRow("SELECT merchant,account,provider,reference,state,cents,live,coalesce(transaction_id,''),created FROM pay_orders WHERE id=?", r.ID).Scan(&merchant, &account, &kind, &ref, &state, &cents, &live, &transaction, &created)
		if e != nil {
			return e
		}
		detail, e := loadPaymentDetail(tx, r.ID, cents)
		if e != nil {
			return e
		}
		scene := detail.Price.Scene
		if scene == "" && kind == "wechat" {
			scene = "native"
		}
		if state == "creating" && ref == "" {
			return payments.ErrRemote
		}
		if ref == "" && detail.Digest != "" && (kind == "alipay" || kind == "wechat" || kind == "epay") {
			ref = r.ID
		}
		if detail.Merchant != "" && detail.Merchant != merchant {
			return payments.ErrInvalid
		}
		if merchant != g.Identity() || kind != g.Kind || live != g.Live || r.Transaction == "" || ref == "" || ref != r.Reference ||
			r.Cents <= 0 || detail.Price.Minor != r.Cents || detail.Price.Currency != r.CurrencyCode() ||
			detail.PlatformTrade != "" && detail.PlatformTrade != r.Transaction || r.Scene != "" && r.Scene != scene {
			return payments.ErrInvalid
		}
		if (state == "paid" || state == "sandbox") && transaction == r.Transaction {
			return nil
		}
		if state != "pending" && state != "expired" && state != "cancelled" && state != "error" {
			return payments.ErrInvalid
		}
		// A receipt may beat the periodic sweeper. Revalidate stock and
		// sale permissions just as for a receipt after a recorded expiry.
		if state == "pending" && detail.due(created, time.Now().Unix()) && detail.Business != nil {
			if e = releaseDirect(tx, &detail); e != nil {
				return e
			}
		}
		next := "sandbox"
		if live {
			next = "paid"
		}
		var duplicate int
		if e = tx.QueryRow("SELECT count(*) FROM pay_orders WHERE provider=? AND transaction_id=?", kind, r.Transaction).Scan(&duplicate); e != nil {
			return e
		}
		if duplicate != 0 {
			return payments.ErrInvalid
		}
		if _, e = tx.Exec("UPDATE pay_orders SET state=?,settled=?,transaction_id=?,checkout='',qr='' WHERE id=?", next, time.Now().Unix(), r.Transaction, r.ID); e != nil {
			return e
		}
		detail.Archived = false
		detail.Next, detail.CheckingUntil = 0, 0
		detail.ProbeState = "confirmed"
		if detail.Business != nil {
			if live {
				detail.Delivery = "paid"
				if e = enqueuePaid(tx, r.ID); e != nil {
					return e
				}
				direct = true
			} else {
				if e = releaseDirect(tx, &detail); e != nil {
					return e
				}
				detail.Delivery = "sandbox"
			}
		} else if live {
			if e = commerceCredit(tx, account, kind, r.ID, "CNY", cents); e != nil {
				return e
			}
			detail.Delivery = "credited"
		}
		if e = savePaymentDetail(tx, r.ID, &detail); e != nil {
			return e
		}
		paid = live
		return audit(tx, "payments/"+kind, next, r.ID)
	})
	if err == nil && paid {
		p.alert(g, paymentPaid, r.ID)
		if direct {
			// An authenticated receipt is already durable. Even transient
			// deployment errors must not ask the gateway to charge again.
			_ = p.deliverPaidBatch()
		}
	}
	return err
}

func (p *paymentServer) capture(user string, r *http.Request) error {
	var o payments.Order
	var g payments.Gateway
	var claimed, deadline int64
	// Claim the local order before leaving the transaction. Cancellation,
	// archive, expiry and reconciliation already honor this bounded lease.
	e := p.db.Update(func(tx *sql.Tx) error {
		var merchant, state string
		var created int64
		current, err := commercePrincipal(tx, r)
		if err != nil || current != user {
			return problem(401, "登录状态已变化")
		}
		err = tx.QueryRow("SELECT id,cents,reference,merchant,state,created FROM pay_orders WHERE id=? AND account=? AND provider='paypal'", r.PathValue("id"), user).Scan(&o.ID, &o.Cents, &o.Reference, &merchant, &state, &created)
		if err != nil {
			return err
		}
		if state == "paid" || state == "sandbox" {
			return nil
		}
		cfg, err := paymentConfig(tx)
		if err != nil {
			return err
		}
		g = p.providers()["paypal"]
		if g.Kind != "paypal" || g.Identity() != merchant || cfg.Active["paypal"] != merchant || state != "pending" {
			return problem(409, "订单已关闭或渠道身份已变更")
		}
		d, err := loadPaymentDetail(tx, o.ID, o.Cents)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if d.archivedOrExpired(created, now) {
			return problem(409, "收银台已过期，请核对订单")
		}
		if d.CheckingUntil > now {
			if d.ProbeState == "capturing" {
				return nil
			}
			return problem(409, "订单正在核对，请稍后再试")
		}
		deadline = earlierDeadline(d.deadline(created), d.Expires)
		o.Currency, o.Cents = d.Price.Currency, d.Price.Minor
		claimed = now + 60
		d.CheckingUntil, d.ProbeState = claimed, "capturing"
		return savePaymentDetail(tx, o.ID, &d)
	})
	if e != nil || claimed == 0 {
		return e
	}
	until := time.Now().Add(24 * time.Second)
	if deadline > 0 && deadline < until.Unix()+1 {
		until = time.Unix(deadline, 0)
	}
	ctx, cancel := context.WithDeadline(r.Context(), until)
	defer cancel()
	receipt, e := g.Capture(ctx, o)
	if e != nil {
		if releaseErr := p.db.Update(func(tx *sql.Tx) error {
			row, d, err := readPayment(tx, o.ID)
			if err != nil || row.Settled != 0 || d.CheckingUntil != claimed || d.ProbeState != "capturing" {
				return err
			}
			d.CheckingUntil, d.ProbeState = 0, "unavailable"
			return savePaymentDetail(tx, o.ID, &d)
		}); releaseErr != nil {
			return releaseErr
		}
		if !errors.Is(e, payments.ErrPending) && !errors.Is(e, payments.ErrIgnore) {
			p.alert(g, "扣款确认异常", o.ID)
		}
		return problem(409, "尚未确认收款，请先在 PayPal 完成授权，再检查订单")
	}
	if e = p.settle(g, receipt); e != nil {
		p.alert(g, "结算核验失败", o.ID)
		return problem(409, "订单核验失败，请联系管理员核对")
	}
	return nil
}
func (p *paymentServer) hook(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("provider")
	g, ok := p.providers()[kind]
	if !ok || r.Method == http.MethodGet && kind != "epay" {
		http.NotFound(w, r)
		return
	}
	var body []byte
	var e error
	if r.Method == http.MethodGet {
		body = []byte(r.URL.RawQuery)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		body, e = io.ReadAll(r.Body)
	}
	if e != nil || len(body) == 0 || len(body) > 256<<10 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	receipt, e := g.Verify(ctx, r.Header, body)
	if e == nil && g.Bridge {
		confirmed, err := g.Query(ctx, payments.Order{ID: receipt.ID, Reference: receipt.Reference, Cents: receipt.Cents})
		if errors.Is(err, payments.ErrPending) || errors.Is(err, payments.ErrIgnore) {
			e = payments.ErrRemote
		} else if err != nil {
			e = err
		} else if confirmed.Transaction != receipt.Transaction {
			e = payments.ErrInvalid
		}
	}
	if e == nil {
		e = p.settle(g, receipt)
	}
	switch {
	case e == nil, errors.Is(e, payments.ErrIgnore), errors.Is(e, payments.ErrPending):
		if kind == "wechat" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "success")
	case errors.Is(e, payments.ErrInvalid), errors.Is(e, sql.ErrNoRows):
		p.alert(g, "回调核验失败", "")
		w.WriteHeader(http.StatusBadRequest)
	default:
		p.alert(g, "回调处理异常", "")
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}
