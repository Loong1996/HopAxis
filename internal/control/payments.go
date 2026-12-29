package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"sort"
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
	Min int64 `json:"min_cents"`
	Max int64 `json:"max_cents"`
	// Pin the entire channel identity, including its mode, when enabling it.
	Active      map[string]string `json:"active"`
	Inline      map[string]string `json:"inline,omitempty"`
	AlertPaid   bool              `json:"alert_paid"`
	AlertFailed bool              `json:"alert_failed"`
}
type paymentChannel struct {
	Inline    bool   `json:"inline,omitempty"`
	CanInline bool   `json:"can_inline,omitempty"`
	Kind      string `json:"kind"`
	Live      bool   `json:"live"`
	Enabled   bool   `json:"enabled"`
	Hook      string `json:"hook,omitempty"`
	Network   string `json:"network,omitempty"`
}

// GMPay stores an expiring hosted link or a v2 inline quote in checkout.
// The separate reference remains available for settlement after checkout is cleared.
type paymentQuote struct {
	Version int    `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`
	Address string `json:"address,omitempty"`
	USDT    string `json:"usdt"`
	Expires int64  `json:"expires"`
}
type paymentOrder struct {
	Address     string `json:"address,omitempty"`
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	Live        bool   `json:"live"`
	Cents       int64  `json:"cents"`
	Status      string `json:"status"`
	Created     int64  `json:"created"`
	Settled     int64  `json:"settled,omitempty"`
	Account     string `json:"account,omitempty"`
	URL         string `json:"url,omitempty"`
	QR          bool   `json:"qr,omitempty"`
	Transaction string `json:"transaction,omitempty"`
	Network     string `json:"network,omitempty"`
	USDT        string `json:"usdt,omitempty"`
	Expires     int64  `json:"expires,omitempty"`
}
type paymentServer struct {
	*Server
	gateways map[string]payments.Gateway
	invalid  bool
	alerts   paymentAlerts
}

func init() {
	register(module{App: "payments", Schema: paymentSchema, Routes: func(s *Server, mux *http.ServeMux) {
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
		p.routes(mux)
	}})
}

func (p *paymentServer) routes(m *http.ServeMux) {
	p.adminRoute(m, "GET /payments", func(r *http.Request) (any, error) { return p.list("") })
	p.adminRoute(m, "POST /payments/settings", p.configure)
	m.HandleFunc("GET /api/v2/pay", func(w http.ResponseWriter, r *http.Request) {
		user, e := commercePrincipal(p.db, r)
		if e != nil {
			write(w, nil, e)
			return
		}
		v, e := p.list(user)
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
	m.HandleFunc("GET /api/v2/pay/orders/{id}/qr", p.qr)
	m.HandleFunc("POST /api/v2/pay/hook/{provider}", p.hook)
	m.HandleFunc("GET /api/v2/pay/hook/{provider}", p.hook)
}

func paymentConfig(db persist.DB) (paymentSettings, error) {
	c := paymentSettings{Min: 100, Max: 100000}
	e := persist.Load(db, "payment-config", &c)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return c, e
}
func (p *paymentServer) configure(r *http.Request) (any, error) {
	var input struct {
		Min         int64    `json:"min_cents"`
		Max         int64    `json:"max_cents"`
		Enabled     []string `json:"enabled"`
		Inline      []string `json:"inline"`
		AlertPaid   *bool    `json:"alert_paid"`
		AlertFailed *bool    `json:"alert_failed"`
	}
	if e := decode(r, &input); e != nil {
		return nil, e
	}
	if input.Min < 1 || input.Max < input.Min || input.Max > 100000000 {
		return nil, problem(422, "单笔范围须在 0.01 至 1,000,000 元内")
	}
	settings := paymentSettings{Min: input.Min, Max: input.Max, Active: map[string]string{}}
	for _, kind := range input.Enabled {
		g, ok := p.gateways[kind]
		if !ok {
			return nil, problem(422, "未加载该支付渠道凭据")
		}
		settings.Active[kind] = g.Identity()
	}
	settings.Inline = map[string]string{}
	for _, kind := range input.Inline {
		if settings.Active[kind] == "" || !p.gateways[kind].CanInline() {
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
		// Legacy clients omit the new settings. Never carry an opt-in to a new merchant.
		if input.Inline == nil {
			for kind, identity := range previous.Inline {
				if settings.Active[kind] == identity && p.gateways[kind].CanInline() {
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

func (p *paymentServer) list(user string) (any, error) {
	settings, e := paymentConfig(p.db)
	if e != nil {
		return nil, e
	}
	channels := []paymentChannel{}
	for kind, g := range p.gateways {
		channel := paymentChannel{Kind: kind, Enabled: settings.Active[kind] == g.Identity(), Live: g.Live, Network: g.USDTNetwork()}
		if user == "" {
			channel.CanInline = g.CanInline()
			channel.Hook = g.Origin + "/api/v2/pay/hook/" + kind
		} else if !channel.Enabled {
			continue
		}
		channel.Inline = channel.Enabled && g.CanInline() && settings.Inline[kind] == g.Identity()
		channels = append(channels, channel)
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].Kind < channels[j].Kind })
	query := `SELECT id,provider,live,cents,state,created,coalesce(settled,0),account,checkout,qr<>'',coalesce(transaction_id,''),merchant FROM pay_orders `
	var args []any
	if user != "" {
		query += "WHERE account=? "
		args = append(args, user)
	}
	rows, e := p.db.Query(query+"ORDER BY created DESC, rowid DESC LIMIT 100", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	orders := []paymentOrder{}
	for rows.Next() {
		var o paymentOrder
		var identity string
		if e = rows.Scan(&o.ID, &o.Provider, &o.Live, &o.Cents, &o.Status, &o.Created, &o.Settled, &o.Account, &o.URL, &o.QR, &o.Transaction, &identity); e != nil {
			return nil, e
		}
		if user != "" {
			o.Account = ""
			o.Transaction = ""
		}
		o.Network = (payments.Gateway{Kind: o.Provider}).USDTNetwork()
		now := time.Now().Unix()
		// Do not advertise stale redirect URLs or merchant receipts to other users.
		if user == "" || o.Status != "pending" || settings.Active[o.Provider] != identity || p.gateways[o.Provider].Identity() != identity || now-o.Created >= 1800 {
			o.URL = ""
			o.QR = false
		} else if o.Network != "" {
			var quote paymentQuote
			raw := o.URL
			o.URL = ""
			if json.Unmarshal([]byte(raw), &quote) == nil && quote.USDT != "" && quote.Expires > now {
				if quote.Address == "" && quote.URL != "" {
					o.URL, o.USDT, o.Expires = quote.URL, quote.USDT, min(quote.Expires, o.Created+1800)
				} else if quote.Version == 2 && quote.URL == "" && settings.Inline[o.Provider] == identity && p.gateways[o.Provider].ValidInlineQuote(quote.Address, quote.USDT) {
					o.Address, o.USDT, o.Expires = quote.Address, quote.USDT, min(quote.Expires, o.Created+1800)
				}
			}
		}
		orders = append(orders, o)
	}
	result := map[string]any{"channels": channels, "orders": orders, "min_cents": settings.Min, "max_cents": settings.Max}
	if user == "" {
		result["invalid"] = p.invalid
		result["alert_paid"], result["alert_failed"] = settings.AlertPaid, settings.AlertFailed
	} else {
		result["account"] = user
	}
	return result, rows.Err()
}

func (p *paymentServer) create(user string, r *http.Request) (any, error) {
	var v struct {
		Account string `json:"account"`
		Kind    string `json:"provider"`
		Cents   int64  `json:"cents"`
		Request string `json:"request_id"`
	}
	if e := decode(r, &v); e != nil {
		return nil, e
	}
	// Tabs share a cookie. The account on the form confirms intent only.
	// Never use it to select the owner or to resolve an idempotency key.
	if v.Account == "" {
		return nil, problem(400, "请提交确认交易时的账户 ID")
	}
	if v.Account != user {
		return nil, problem(401, "登录状态已变更")
	}
	g, ok := p.gateways[v.Kind]
	if !ok {
		return nil, problem(409, "支付渠道未开启")
	}
	if !commerceKey.MatchString(v.Request) {
		return nil, problem(422, "无效请求编号")
	}
	id := payments.NewID()
	created, inline := false, false
	e := p.db.Update(func(tx *sql.Tx) error {
		current, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if current != user {
			return problem(401, "登录状态已变更")
		}
		cfg, e := paymentConfig(tx)
		if e != nil {
			return e
		}
		if cfg.Active[v.Kind] != g.Identity() {
			return problem(409, "支付渠道未开启")
		}
		inline = cfg.Inline[v.Kind] == g.Identity()
		if g.USDTNetwork() != "" && v.Cents < 2 {
			return problem(422, "USDT 渠道的充值金额必须大于 0.01 元")
		}
		if v.Cents < cfg.Min || v.Cents > cfg.Max {
			return problem(422, "金额不在允许范围内")
		}
		var kind string
		var cents int64
		e = tx.QueryRow("SELECT id,provider,cents FROM pay_orders WHERE account=? AND request=?", user, v.Request).Scan(&id, &kind, &cents)
		if e == nil {
			if v.Kind != kind || v.Cents != cents {
				return problem(409, "请求编号已用于不同的订单")
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		now := time.Now().Unix()
		var n int
		if e = tx.QueryRow("SELECT count(*) FROM pay_orders WHERE account=? AND created>?", user, now-60).Scan(&n); e != nil {
			return e
		}
		if n >= 6 {
			return problem(429, "创建订单过于频繁，请稍后再试")
		}
		_, e = tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created) VALUES(?,?,?,?,?,?,?,'creating',?)", id, user, v.Request, v.Kind, g.Identity(), g.Live, v.Cents, now)
		created = e == nil
		return e
	})
	if e != nil {
		return nil, e
	}
	if created {
		ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
		defer cancel()
		result, e := g.Create(ctx, payments.Order{ID: id, Cents: v.Cents, Inline: inline})
		if e != nil {
			_, _ = p.db.Exec("UPDATE pay_orders SET state='error' WHERE id=? AND state='creating'", id)
			p.alert(g, "建单失败", id)
			return nil, problem(502, "支付渠道未返回有效收银台，请核对配置与币种")
		}
		checkout := result.URL
		if g.USDTNetwork() != "" {
			quote := paymentQuote{URL: result.URL, Address: result.Address, USDT: result.USDT, Expires: result.Expires}
			if inline {
				quote.Version = g.CallbackVersion
			}
			raw, err := json.Marshal(quote)
			if err != nil {
				return nil, err
			}
			checkout = string(raw)
		}
		if _, e = p.db.Exec("UPDATE pay_orders SET state='pending',checkout=?,qr=?,reference=? WHERE id=? AND state='creating'", checkout, result.QR, result.Reference, id); e != nil {
			return nil, e
		}
	}
	return map[string]string{"id": id}, nil
}

func (p *paymentServer) qr(w http.ResponseWriter, r *http.Request) {
	user, e := commercePrincipal(p.db, r)
	if e != nil {
		write(w, nil, e)
		return
	}
	var code, merchant string
	e = p.db.QueryRow("SELECT qr,merchant FROM pay_orders WHERE id=? AND account=? AND provider='wechat' AND created>? AND state='pending'", r.PathValue("id"), user, time.Now().Unix()-1800).Scan(&code, &merchant)
	cfg, err := paymentConfig(p.db)
	if e != nil || err != nil || code == "" || p.gateways["wechat"].Identity() != merchant || cfg.Active["wechat"] != merchant {
		http.NotFound(w, r)
		return
	}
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
	paid := false
	err := p.db.Update(func(tx *sql.Tx) error {
		var merchant, account, kind, ref, state, transaction string
		var cents int64
		var live bool
		e := tx.QueryRow("SELECT merchant,account,provider,reference,state,cents,live,coalesce(transaction_id,'') FROM pay_orders WHERE id=?", r.ID).Scan(&merchant, &account, &kind, &ref, &state, &cents, &live, &transaction)
		if e != nil {
			return e
		}
		if merchant != g.Identity() || kind != g.Kind || live != g.Live || r.Transaction == "" || ref == "" || ref != r.Reference || r.Cents <= 0 || cents != r.Cents {
			return payments.ErrInvalid
		}
		if (state == "paid" || state == "sandbox") && transaction == r.Transaction {
			return nil
		}
		if state != "pending" {
			return payments.ErrInvalid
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
		if live {
			if e = commerceCredit(tx, account, kind, r.ID, "CNY", cents); e != nil {
				return e
			}
		}
		paid = live
		return audit(tx, "payments/"+kind, next, r.ID)
	})
	if err == nil && paid {
		p.alert(g, paymentPaid, r.ID)
	}
	return err
}

func (p *paymentServer) capture(user string, r *http.Request) error {
	var o payments.Order
	var merchant, state string
	e := p.db.QueryRow("SELECT id,cents,reference,merchant,state FROM pay_orders WHERE id=? AND account=? AND provider='paypal'", r.PathValue("id"), user).Scan(&o.ID, &o.Cents, &o.Reference, &merchant, &state)
	if e != nil {
		return e
	}
	if state == "paid" || state == "sandbox" {
		return nil
	}
	g, ok := p.gateways["paypal"]
	cfg, e := paymentConfig(p.db)
	if e != nil {
		return e
	}
	if !ok || g.Identity() != merchant || cfg.Active["paypal"] != merchant || state != "pending" {
		return problem(409, "订单已关闭或渠道身份已变更")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	receipt, e := g.Capture(ctx, o)
	if e != nil {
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
	g, ok := p.gateways[kind]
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
