// Package payments builds checkouts and authenticates settlement evidence.
// The controller owns the immutable local order and the credit transaction.
package payments

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Channel struct {
	CID             string `json:"cid,omitempty"`
	Bridge          bool   `json:"bridge,omitempty"`
	Merchant        string `json:"merchant"`
	App             string `json:"app,omitempty"`
	Secret          string `json:"secret,omitempty"`
	Webhook         string `json:"webhook,omitempty"`
	Private         string `json:"private_pem,omitempty"`
	Public          string `json:"public_pem,omitempty"`
	Serial          string `json:"merchant_serial,omitempty"`
	KeyID           string `json:"platform_key_id,omitempty"`
	Endpoint        string `json:"endpoint,omitempty"`
	Method          string `json:"method,omitempty"`
	CallbackVersion int    `json:"callback_version,omitempty"`
	Live            bool   `json:"live"`
}
type Config struct {
	Origin   string             `json:"origin"`
	Channels map[string]Channel `json:"channels"`
}

type Gateway struct {
	Kind   string
	Origin string
	Channel
	// Panel gateways pin DNS resolution. Tests substitute a local transport.
	transport http.RoundTripper
}

type Checkout struct {
	QuoteTrade    string
	PlatformTrade string
	URL           string
	Reference     string
	QR            string
	USDT          string
	Address       string
	Expires       int64
}
type Order struct {
	Product      string
	Minutes      int
	Currency     string
	Scene        string
	ClientIP     string
	Subscription bool
	ID           string
	Cents        int64
	Reference    string
	Inline       bool
}
type Receipt struct {
	Currency    string
	Scene       string
	ID          string
	Cents       int64
	Transaction string
	Reference   string
}

var (
	ErrInvalid    = errors.New("支付验证未通过")
	ErrRemote     = errors.New("支付渠道未确认，请核对渠道状态")
	ErrPending    = errors.New("支付尚未完成")
	ErrIgnore     = errors.New("无关通知")
	cidPattern    = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	idPattern     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	orderPattern  = regexp.MustCompile(`^HA[0-9a-f]{28}$`)
	amountPattern = regexp.MustCompile(`^([0-9]{1,8})(?:\.([0-9]{1,2}))?$`)
)

func secureOrigin(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.Path == "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && raw == "https://"+u.Host
}

func Load(r io.Reader) (map[string]Gateway, error) {
	var c Config
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(&struct{}{}) != io.EOF || !secureOrigin(c.Origin) {
		return nil, errors.New("支付配置文件或公开 HTTPS 地址无效")
	}
	out := map[string]Gateway{}
	for kind, p := range c.Channels {
		g := Gateway{Kind: kind, Origin: c.Origin, Channel: p}
		if !g.valid() {
			return nil, errors.New("请核对支付渠道字段、模式、商户身份和密钥")
		}
		out[kind] = g
	}
	return out, nil
}
func (g Gateway) valid() bool {
	if !idPattern.MatchString(g.Merchant) || strings.ContainsAny(g.Secret+g.Webhook+g.App, "\r\n\t ") {
		return false
	}
	if g.Kind != "epay" && g.CID != "" || g.Bridge && g.Kind != "epay" && g.USDTNetwork() == "" {
		return false
	}
	if g.USDTNetwork() != "" {
		return g.Live && g.CallbackVersion == 2 && secureOrigin(g.Endpoint) &&
			len(g.Secret) >= 16 && g.Method == "" && g.Private == "" && g.Public == "" &&
			g.App == "" && g.Webhook == "" && g.KeyID == "" && g.Serial == ""
	}
	if g.CallbackVersion != 0 {
		return false
	}
	switch g.Kind {
	case "stripe":
		mode := "test"
		if g.Live {
			mode = "live"
		}
		return strings.HasPrefix(g.Merchant, "acct_") && strings.HasPrefix(g.Secret, "sk_"+mode+"_") && strings.HasPrefix(g.Webhook, "whsec_")
	case "paypal":
		return idPattern.MatchString(g.App) && g.Secret != "" && idPattern.MatchString(g.Webhook)
	case "wechat", "alipay", "epay":
		priv, e := privateKey(g.Private)
		if e != nil {
			return false
		}
		pub, e := publicKey(g.Public)
		if e != nil || priv.PublicKey.Equal(pub) {
			return false
		}
		if g.Kind == "epay" {
			return g.Live && (g.CID == "" || cidPattern.MatchString(g.CID)) && secureOrigin(g.Endpoint) && (g.Method == "alipay" || g.Method == "wxpay")
		}
		if !idPattern.MatchString(g.App) {
			return false
		}
		if g.Kind == "wechat" {
			return g.Live && len(g.Secret) == 32 && idPattern.MatchString(g.Serial) && idPattern.MatchString(g.KeyID)
		}
		return true
	}
	return false
}

func (g Gateway) Identity() string {
	// Rotation of a signing key doesn't change the recipient. Changing the
	// merchant, payment product or environment must invalidate open orders.
	parts := []string{g.Kind, g.Origin, g.Merchant, g.App, g.Endpoint, g.Method, strconv.FormatBool(g.Live)}
	if g.CID != "" || g.Bridge {
		parts = append(parts, g.CID, strconv.FormatBool(g.Bridge))
	}
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return fmt.Sprintf("%x", h)
}

func NewID() string {
	var b [14]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return fmt.Sprintf("HA%x", b)
}
func money(n int64) string { return fmt.Sprintf("%d.%02d", n/100, n%100) }
func amount(v string) int64 {
	m := amountPattern.FindStringSubmatch(v)
	if m == nil {
		return -1
	}
	main, _ := strconv.ParseInt(m[1], 10, 64)
	frac, _ := strconv.ParseInt((m[2] + "00")[:2], 10, 64)
	return main*100 + frac
}
func (g Gateway) hook() string { return g.Origin + "/api/v2/pay/hook/" + g.Kind }
func (g Gateway) Create(ctx context.Context, o Order) (Checkout, error) {
	if _, ok := Scale(g.Kind, o.currency()); !ok || !ValidProduct(o.Product) || o.Minutes < 0 || o.Minutes > 10080 || !supportedScene(g.Kind, o.Scene) || !orderPattern.MatchString(o.ID) || o.Cents <= 0 || o.Cents > 100000000 || o.Inline && !g.CanInline() {
		return Checkout{}, ErrInvalid
	}
	if network := g.USDTNetwork(); network != "" {
		return g.gmpayCheckout(ctx, o, network)
	}
	switch g.Kind {
	case "stripe":
		return g.stripeCheckout(ctx, o)
	case "paypal":
		return g.paypalCheckout(ctx, o)
	case "alipay", "epay":
		if g.Kind == "alipay" && o.Scene == "qr" {
			return g.alipayQR(ctx, o)
		}
		if g.Kind == "epay" && o.Scene == "api" {
			return g.epayCheckout(ctx, o)
		}
		return g.signedRedirect(o)
	case "wechat":
		return g.wechatCheckout(ctx, o)
	}
	return Checkout{}, ErrInvalid
}
func (g Gateway) Verify(ctx context.Context, h http.Header, raw []byte) (Receipt, error) {
	var r Receipt
	var e error
	switch g.Kind {
	case "stripe":
		r, e = g.stripeVerify(ctx, h, raw)
	case "paypal":
		r, e = g.paypalVerify(ctx, h, raw)
	case "wechat":
		r, e = g.wechatVerify(h, raw)
	case "alipay", "epay":
		r, e = g.signedVerify(raw)
	default:
		network := g.USDTNetwork()
		if network == "" {
			return r, ErrInvalid
		}
		r, e = g.gmpayVerify(raw, network)
	}
	if e != nil {
		return Receipt{}, e
	}
	if r.Cents <= 0 || !orderPattern.MatchString(r.ID) || !idPattern.MatchString(r.Transaction) {
		return Receipt{}, ErrInvalid
	}
	return r, nil
}

func (g Gateway) send(ctx context.Context, req *http.Request) ([]byte, http.Header, error) {
	return g.sendStatus(ctx, req, 0)
}
func (g Gateway) sendStatus(ctx context.Context, req *http.Request, allow int) ([]byte, http.Header, error) {
	client := http.Client{Timeout: 12 * time.Second, Transport: g.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req.WithContext(ctx))
	if e != nil {
		return nil, nil, ErrRemote
	}
	defer res.Body.Close()
	if (res.StatusCode < 200 || res.StatusCode >= 300) && res.StatusCode != allow {
		return nil, nil, ErrRemote
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if e != nil || len(raw) > 1<<20 {
		return nil, nil, ErrRemote
	}
	return raw, res.Header, nil
}
func (g Gateway) do(ctx context.Context, method, address, token string, payload []byte, mime, key string, out any) error {
	req, e := http.NewRequest(method, address, bytes.NewReader(payload))
	if e != nil {
		return ErrRemote
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	if key != "" {
		if g.Kind == "paypal" {
			req.Header.Set("PayPal-Request-Id", key)
			req.Header.Set("Prefer", "return=representation")
		} else {
			req.Header.Set("Idempotency-Key", key)
		}
	}
	raw, _, e := g.send(ctx, req)
	if e != nil || json.Unmarshal(raw, out) != nil {
		return ErrRemote
	}
	return nil
}
func checkoutURL(value, host string) bool {
	u, e := url.Parse(value)
	return e == nil && u.User == nil && u.Host == host && u.Scheme == "https"
}
func fresh(ts string) bool {
	unix, e := strconv.ParseInt(ts, 10, 64)
	now := time.Now().Unix()
	return e == nil && unix >= now-300 && unix <= now+300
}
func privateKey(s string) (*rsa.PrivateKey, error) {
	b, _ := pem.Decode([]byte(s))
	if b == nil {
		return nil, ErrInvalid
	}
	p, e := x509.ParsePKCS1PrivateKey(b.Bytes)
	if e != nil {
		a, e := x509.ParsePKCS8PrivateKey(b.Bytes)
		if e != nil {
			return nil, ErrInvalid
		}
		p, _ = a.(*rsa.PrivateKey)
	}
	if p == nil || p.N.BitLen() < 2048 {
		return nil, ErrInvalid
	}
	return p, nil
}
func publicKey(s string) (*rsa.PublicKey, error) {
	b, _ := pem.Decode([]byte(s))
	if b == nil {
		return nil, ErrInvalid
	}
	value, e := x509.ParsePKIXPublicKey(b.Bytes)
	if e != nil {
		return nil, ErrInvalid
	}
	pk, ok := value.(*rsa.PublicKey)
	if !ok || pk.N.BitLen() < 2048 {
		return nil, ErrInvalid
	}
	return pk, nil
}
func sign(pemText, msg string) (string, error) {
	k, e := privateKey(pemText)
	if e != nil {
		return "", e
	}
	digest := sha256.Sum256([]byte(msg))
	sig, e := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest[:])
	if e != nil {
		return "", ErrInvalid
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}
func verify(pemText, msg, sig string) bool {
	k, e := publicKey(pemText)
	if e != nil {
		return false
	}
	digest := sha256.Sum256([]byte(msg))
	raw, e := base64.StdEncoding.DecodeString(sig)
	return e == nil && rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], raw) == nil
}
func canonical(v url.Values, includeType bool) string {
	var pairs []string
	for k, vals := range v {
		if k == "sign" || !includeType && k == "sign_type" || len(vals) != 1 || vals[0] == "" {
			continue
		}
		pairs = append(pairs, k+"="+vals[0])
	}
	sort.Slice(pairs, func(i, j int) bool { return strings.SplitN(pairs[i], "=", 2)[0] < strings.SplitN(pairs[j], "=", 2)[0] })
	return strings.Join(pairs, "&")
}
