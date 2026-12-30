package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Panel-provided endpoints use a dedicated dialer. File-only deployments
// retain their host's trusted network configuration.
func PanelGateway(kind, origin string, c Channel, transport http.RoundTripper) (Gateway, error) {
	g := Gateway{Kind: kind, Origin: origin, Channel: c, transport: transport}
	if transport == nil || !secureOrigin(origin) || !g.valid() {
		return Gateway{}, ErrInvalid
	}
	if g.Kind == "epay" || g.USDTNetwork() != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || !publicName.MatchString(u.Hostname()) || u.Port() != "" && u.Port() != "443" {
			return Gateway{}, ErrInvalid
		}
	} else if c.Endpoint != "" {
		return Gateway{}, ErrInvalid
	}
	return g, nil
}

var publicName = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,62}\.)+[a-z]{2,63}$`)
var release = regexp.MustCompile(`^v?[0-9]{1,4}(\.[0-9]{1,6}){1,3}([-+][a-zA-Z0-9.-]{1,24})?$`)

// A bridge only receives signed requests addressed to its registered
// origin. Its receipt response is itself a complete v2 notification.
func (g Gateway) bridgeRequest(ctx context.Context, operation, id string) ([]byte, error) {
	f := map[string]string{"pid": g.Merchant, "nonce": NewID(), "network": g.USDTNetwork(), "operation": operation, "timestamp": strconv.FormatInt(time.Now().Unix(), 10), "callback_version": "2"}
	if id != "" {
		f["order_id"] = id
	}
	f["signature"] = gmSign(f, g.Secret)
	payload, _ := json.Marshal(f)
	req, err := http.NewRequest("POST", g.Endpoint+"/hopaxis/v2/"+operation, bytes.NewReader(payload))
	if err != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Content-Type", "application/json")
	raw, _, err := g.send(ctx, req)
	if err != nil {
		return nil, err
	}
	// A paid receipt is additionally pinned to the frozen quote by settle.
	if operation == "receipt" {
		if _, e := gmCallback(raw); e == nil {
			return raw, nil
		}
	}
	fields, e := responseFields(raw)
	if e != nil || len(fields) != len(f)+1 {
		return nil, ErrInvalid
	}
	var out map[string]string
	if json.Unmarshal(raw, &out) != nil {
		return nil, ErrInvalid
	}
	for k, v := range f {
		if k != "signature" && out[k] != v {
			return nil, ErrInvalid
		}
	}
	if !fresh(out["timestamp"]) || !hmac.Equal([]byte(out["signature"]), []byte(gmSign(out, g.Secret))) {
		return nil, ErrInvalid
	}
	if operation == "receipt" && out["status"] == "pending" {
		return nil, ErrPending
	}
	if operation == "version" && release.MatchString(out["version"]) {
		return []byte(out["version"]), nil
	}
	return nil, ErrInvalid
}

// SelfCheck cannot create an order, capture money, or settle a receipt.
// A version banner identifies a build only, never merchant authorization.
func (g Gateway) SelfCheck(ctx context.Context) (string, error) {
	if !g.valid() || !secureOrigin(g.Origin) {
		return "", ErrInvalid
	}
	o := Order{ID: NewID(), Cents: 1}
	switch g.Kind {
	case "stripe":
		return "Stripe 已验证商户身份", g.stripeMerchant(ctx)
	case "paypal":
		_, e := g.ppToken(ctx)
		return "PayPal 应用已获授权，收款商户须在真实订单中核对", e
	case "alipay":
		_, e := g.alipayCall(ctx, o, false)
		if errors.Is(e, ErrPending) || e == nil {
			return "支付宝查单接口 RSA2 验签通过", nil
		}
		return "", e
	case "wechat":
		_, e := g.queryWechat(ctx, o)
		if errors.Is(e, ErrPending) || e == nil {
			return "微信查单接口平台验签通过", nil
		}
		return "", e
	case "epay":
		v, e := g.epayRequest(ctx, o, false)
		if v == nil || v.Get("pid") != g.Merchant || v.Get("out_trade_no") != o.ID || !g.acceptCID(v) {
			return "", ErrInvalid
		}
		if e != nil {
			return "易支付 v2 验签通过，随机查单返回非成功状态，请核对权限", nil
		}
		return "易支付 v2 查单接口验签通过", nil
	default:
		if g.Bridge {
			ver, e := g.bridgeRequest(ctx, "version", "")
			if e != nil {
				return "", e
			}
			return "受信桥接版本 " + string(ver) + "，商户与网络 v2 签名核验通过", nil
		}
		// Direct deployments need not implement the signed bridge extension.
		// Do not send a secret, a signed order or any customer information.
		for _, path := range []string{"/api/v1/version", "/"} {
			req, e := http.NewRequest(http.MethodGet, g.Endpoint+path, nil)
			if e != nil {
				return "", ErrInvalid
			}
			raw, h, e := g.send(ctx, req)
			if e != nil {
				continue
			}
			var v struct {
				Version string `json:"version"`
				Data    struct {
					Version string `json:"version"`
				} `json:"data"`
			}
			_ = json.Unmarshal(raw, &v)
			for _, s := range []string{h.Get("X-GMPay-Version"), h.Get("X-Epusdt-Version"), v.Version, v.Data.Version} {
				if release.MatchString(strings.TrimSpace(s)) {
					return "网关报告版本 " + strings.TrimSpace(s) + "，请另行验证 v2 签名回调及严格到账设置", nil
				}
			}
		}
		return "", ErrRemote
	}
}
