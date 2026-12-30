package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type paymentRules struct {
	RechargeMinutes int    `json:"recharge_minutes"`
	Pending         int    `json:"pending_limit"`
	Recharge        string `json:"recharge_product"`
	Subscription    string `json:"plan_product"`
}

func (v paymentRules) valid() bool {
	return v.RechargeMinutes >= 1 && v.RechargeMinutes <= 10080 && v.Pending >= 0 && v.Pending <= 100 && payments.ValidProduct(v.Recharge) && payments.ValidProduct(v.Subscription)
}
func paymentCanQuery(g payments.Gateway) bool {
	return queryableChannel(g.Kind) && (g.USDTNetwork() == "" || g.Bridge)
}
func paymentButton(g payments.Gateway) string {
	switch g.Kind {
	case "epay":
		if g.Method == "wxpay" {
			return "wechat"
		}
		return "alipay"
	case "wechat", "alipay":
		return g.Kind
	}
	return ""
}
func (cfg paymentSettings) available(g payments.Gateway) bool {
	route := cfg.Routes[paymentButton(g)]
	return cfg.Active[g.Kind] == g.Identity() && (route == "" || route == g.Identity())
}
func maskedMerchant(id string) string {
	if len(id) <= 4 {
		return "••••"
	}
	return "••••" + id[len(id)-4:]
}

type panelMerchant struct {
	Origin  string           `json:"origin"`
	Channel payments.Channel `json:"channel"`
}
type merchantSnapshot struct {
	gateways map[string]payments.Gateway
	invalid  bool
}

// Only panel-defined gateways use this public-only, DNS-pinned HTTPS dialer.
// No environment proxy, redirect or network option is supplied by the UI.
var panelPaymentTransport = http.RoundTripper(&http.Transport{DialContext: themeDial, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10, IdleConnTimeout: 30 * time.Second})

func merchantKey(kind string) string { return "payments/merchant/v1/" + kind }

func (p *paymentServer) providers() map[string]payments.Gateway {
	if view := p.panel.Load(); view != nil {
		return view.gateways
	}
	return p.gateways
}
func (p *paymentServer) vaultInvalid() bool {
	v := p.panel.Load()
	return v != nil && v.invalid
}
func (p *paymentServer) merchants(cfg paymentSettings) *merchantSnapshot {
	if len(cfg.Vault) == 0 {
		return nil
	}
	view := &merchantSnapshot{gateways: maps.Clone(p.gateways)}
	if view.gateways == nil {
		view.gateways = map[string]payments.Gateway{}
	}
	for kind, box := range cfg.Vault {
		delete(view.gateways, kind) // Never silently revert a broken override.
		var record panelMerchant
		raw, e := identity.OpenMaterial(p.auth.Root.Key, merchantKey(kind), box)
		if e != nil || json.Unmarshal([]byte(raw), &record) != nil {
			view.invalid = true
			continue
		}
		g, e := payments.PanelGateway(kind, record.Origin, record.Channel, panelPaymentTransport)
		if e != nil {
			view.invalid = true
			continue
		}
		view.gateways[kind] = g
	}
	return view
}
func (p *paymentServer) restoreMerchants() {
	cfg, e := paymentConfig(p.db)
	if e != nil {
		p.panel.Store(&merchantSnapshot{invalid: true})
		return
	}
	p.panel.Store(p.merchants(cfg))
}

func (p *paymentServer) merchantRoutes(m *http.ServeMux) {
	p.adminRoute(m, "POST /payments/merchants/{kind}", p.saveMerchant)
	p.adminRoute(m, "POST /payments/merchants/{kind}/test", p.checkMerchant)
}
func (p *paymentServer) saveMerchant(r *http.Request) (any, error) {
	if !p.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可以管理商户凭据")
	}
	kind := r.PathValue("kind")
	var input struct {
		panelMerchant
		Revision int64 `json:"revision"`
		Remove   bool  `json:"remove"`
		Confirm  bool  `json:"confirm"`
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 64<<10)
	if decode(r, &input) != nil || !input.Confirm || input.Revision < 1 {
		return nil, problem(400, "请确认替换或移除该渠道凭据")
	}
	var box string
	if !input.Remove {
		if _, e := payments.PanelGateway(kind, input.Origin, input.Channel, panelPaymentTransport); e != nil {
			return nil, problem(422, "请核对商户、模式、签名密钥和 HTTPS 地址，面板网关限公网域名 443 端口")
		}
		payload, e := json.Marshal(input.panelMerchant)
		if e != nil {
			return nil, problem(422, "商户格式无效")
		}
		defer clear(payload)
		box, e = identity.SealMaterial(p.auth.Root.Key, merchantKey(kind), string(payload))
		if e != nil {
			return nil, problem(409, "本机身份不可用，未保存商户")
		}
	}
	p.changes.Lock()
	defer p.changes.Unlock()
	var next *merchantSnapshot
	err := p.db.Update(func(tx *sql.Tx) error {
		cfg, e := paymentConfig(tx)
		if e != nil {
			return e
		}
		if cfg.Revision != input.Revision {
			return problem(409, "设置已变更，请刷新后重新核对")
		}
		if input.Remove && cfg.Vault[kind] == "" {
			return problem(404, "未找到面板商户")
		}
		var n int
		if e = tx.QueryRow("SELECT count(*) FROM pay_orders WHERE provider=? AND live=1 AND (state IN ('pending','creating') OR (state IN ('error','expired','cancelled') AND created>=?))", kind, time.Now().Add(-paymentRecoveryWindow).Unix()).Scan(&n); e != nil {
			return e
		}
		if n > 0 {
			return problem(409, "本渠道仍有待付款或在七日核验期内的正式订单，请先核对")
		}
		if cfg.Vault == nil {
			cfg.Vault = map[string]string{}
		}
		action := "payment_merchant_replace"
		if input.Remove {
			delete(cfg.Vault, kind)
			action = "payment_merchant_remove"
		} else {
			cfg.Vault[kind] = box
		}
		delete(cfg.Active, kind)
		delete(cfg.Inline, kind)
		if old, ok := p.providers()[kind]; ok {
			if b := paymentButton(old); b != "" && cfg.Routes[b] == old.Identity() {
				delete(cfg.Routes, b)
			}
		}
		cfg.Revision++
		next = p.merchants(cfg)
		if err := persist.Save(tx, "payment-config", cfg); err != nil {
			return err
		}
		return audit(tx, "admin", action, kind)
	})
	if err == nil {
		p.panel.Store(next)
	}
	return nil, err
}

func (p *paymentServer) checkMerchant(r *http.Request) (any, error) {
	if !p.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可自检")
	}
	var in struct {
		Revision int64 `json:"revision"`
	}
	if decode(r, &in) != nil {
		return nil, problem(400, "请刷新商户配置")
	}
	if !p.portalAuth.allow("pay-test/"+sshSession(r), 12, time.Minute) {
		return nil, problem(429, "自检频繁，请稍后再试")
	}
	cfg, e := paymentConfig(p.db)
	if e != nil {
		return nil, e
	}
	g, ok := p.providers()[r.PathValue("kind")]
	if !ok || in.Revision != cfg.Revision {
		return nil, problem(409, "商户配置已变化或未加载")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	summary, e := g.SelfCheck(ctx)
	if e != nil {
		return nil, problem(502, "自检未通过，请核对网关版本、接口权限、签名和商户配置。未建单或扣款。")
	}
	return map[string]string{"summary": summary}, nil
}
