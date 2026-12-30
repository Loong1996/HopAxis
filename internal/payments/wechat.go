package payments

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (g Gateway) wechatSignature(h http.Header, raw []byte) bool {
	ts, n := h.Get("Wechatpay-Timestamp"), h.Get("Wechatpay-Nonce")
	return fresh(ts) && n != "" && h.Get("Wechatpay-Serial") == g.KeyID && verify(g.Public, ts+"\n"+n+"\n"+string(raw)+"\n", h.Get("Wechatpay-Signature"))
}
func (g Gateway) wechatRequest(ctx context.Context, method, path string, raw []byte) ([]byte, error) {
	req, e := http.NewRequest(method, "https://api.mch.weixin.qq.com"+path, bytes.NewReader(raw))
	if e != nil {
		return nil, ErrInvalid
	}
	nonce, ts := rand.Text(), strconv.FormatInt(time.Now().Unix(), 10)
	signature, e := sign(g.Private, method+"\n"+path+"\n"+ts+"\n"+nonce+"\n"+string(raw)+"\n")
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", fmt.Sprintf(`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`, g.Merchant, nonce, ts, g.Serial, signature))
	req.Header.Set("Wechatpay-Serial", g.KeyID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	allow := 0
	if method == http.MethodGet {
		allow = 404
	}
	result, h, e := g.sendStatus(ctx, req, allow)
	if e != nil {
		return nil, e
	}
	if !g.wechatSignature(h, result) {
		return nil, ErrInvalid
	}
	return result, nil
}

func (g Gateway) wechatCheckout(ctx context.Context, o Order) (Checkout, error) {
	path := "/v3/pay/transactions/native"
	deadline := time.Now().Add(time.Duration(min(o.minutes(), 24*60)) * time.Minute).UTC()
	body := map[string]any{
		"appid": g.App, "mchid": g.Merchant, "description": o.description(), "out_trade_no": o.ID, "notify_url": g.hook(),
		"amount":      map[string]any{"total": o.Cents, "currency": "CNY"},
		"time_expire": deadline.Format(time.RFC3339),
	}
	if o.Scene == "h5" {
		if net.ParseIP(o.ClientIP) == nil {
			return Checkout{}, ErrInvalid
		}
		path = "/v3/pay/transactions/h5"
		body["scene_info"] = map[string]any{"payer_client_ip": o.ClientIP, "h5_info": map[string]string{"type": "Wap", "app_name": "HopAxis", "app_url": g.Origin}}
	}
	raw, _ := json.Marshal(body)
	result, e := g.wechatRequest(ctx, http.MethodPost, path, raw)
	if e != nil {
		return Checkout{}, e
	}
	var res struct {
		Code string `json:"code_url"`
		URL  string `json:"h5_url"`
	}
	if json.Unmarshal(result, &res) != nil {
		return Checkout{}, ErrInvalid
	}
	if o.Scene == "h5" {
		if !checkoutURL(res.URL, "wx.tenpay.com") || len(res.URL) > 8192 || res.Code != "" {
			return Checkout{}, ErrInvalid
		}
		back := url.QueryEscape(g.Origin + "/pay?order=" + o.ID)
		separator := "&"
		if !strings.Contains(res.URL, "?") {
			separator = "?"
		}
		return Checkout{Reference: o.ID, URL: res.URL + separator + "redirect_url=" + back, Expires: time.Now().Unix() + 300}, nil
	}
	if !strings.HasPrefix(res.Code, "weixin://wxpay/") || len(res.Code) > 1024 || res.URL != "" {
		return Checkout{}, ErrInvalid
	}
	return Checkout{Reference: o.ID, QR: res.Code, Expires: deadline.Unix()}, nil
}

func (g Gateway) queryWechat(ctx context.Context, o Order) (Receipt, error) {
	path := "/v3/pay/transactions/out-trade-no/" + o.ID + "?mchid=" + url.QueryEscape(g.Merchant)
	body, err := g.wechatRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return Receipt{}, err
	}
	var missing struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &missing) == nil && missing.Code == "ORDER_NOT_EXIST" {
		return Receipt{}, ErrPending
	}
	return g.readWechat(body)
}
func (g Gateway) wechatVerify(h http.Header, data []byte) (Receipt, error) {
	if !g.wechatSignature(h, data) {
		return Receipt{}, ErrInvalid
	}
	var notify struct {
		Type     string `json:"event_type"`
		Resource struct {
			Algorithm  string `json:"algorithm"`
			Ciphertext string `json:"ciphertext"`
			Nonce      string `json:"nonce"`
			AAD        string `json:"associated_data"`
			Original   string `json:"original_type"`
		} `json:"resource"`
	}
	if json.Unmarshal(data, &notify) != nil {
		return Receipt{}, ErrInvalid
	}
	if notify.Type != "TRANSACTION.SUCCESS" {
		return Receipt{}, ErrIgnore
	}
	r := notify.Resource
	if r.Algorithm != "AEAD_AES_256_GCM" || r.Original != "transaction" || len(g.Secret) != 32 {
		return Receipt{}, ErrInvalid
	}
	enc, err := base64.StdEncoding.DecodeString(r.Ciphertext)
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	block, err := aes.NewCipher([]byte(g.Secret))
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	aead, err := cipher.NewGCM(block)
	if err != nil || len(r.Nonce) != aead.NonceSize() {
		return Receipt{}, ErrInvalid
	}
	plain, err := aead.Open(nil, []byte(r.Nonce), enc, []byte(r.AAD))
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	return g.readWechat(plain)
}
func (g Gateway) readWechat(plain []byte) (Receipt, error) {
	var tx struct {
		App         string `json:"appid"`
		Merchant    string `json:"mchid"`
		Status      string `json:"trade_state"`
		Trade       string `json:"trade_type"`
		Order       string `json:"out_trade_no"`
		Transaction string `json:"transaction_id"`
		Money       struct {
			Total    int64  `json:"total"`
			Currency string `json:"currency"`
		} `json:"amount"`
	}
	if json.Unmarshal(plain, &tx) != nil || tx.App != g.App || tx.Merchant != g.Merchant || !orderPattern.MatchString(tx.Order) {
		return Receipt{}, ErrInvalid
	}
	if tx.Status != "SUCCESS" {
		return Receipt{}, ErrPending
	}
	if tx.Trade != "NATIVE" && tx.Trade != "MWEB" || tx.Money.Currency != "CNY" {
		return Receipt{}, ErrInvalid
	}
	scene := "native"
	if tx.Trade == "MWEB" {
		scene = "h5"
	}
	return Receipt{Scene: scene, ID: tx.Order, Cents: tx.Money.Total, Transaction: tx.Transaction, Reference: tx.Order}, nil
}
