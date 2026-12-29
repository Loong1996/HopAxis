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
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (g Gateway) wechatSignature(h http.Header, raw []byte) bool {
	ts, n := h.Get("Wechatpay-Timestamp"), h.Get("Wechatpay-Nonce")
	return fresh(ts) && n != "" && h.Get("Wechatpay-Serial") == g.KeyID && verify(g.Public, ts+"\n"+n+"\n"+string(raw)+"\n", h.Get("Wechatpay-Signature"))
}
func (g Gateway) wechatCheckout(ctx context.Context, o Order) (Checkout, error) {
	const path = "/v3/pay/transactions/native"
	raw, _ := json.Marshal(map[string]any{
		"appid": g.App, "mchid": g.Merchant, "description": "HopAxis account credit",
		"out_trade_no": o.ID, "notify_url": g.hook(), "amount": map[string]any{"total": o.Cents, "currency": "CNY"},
		"time_expire": time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339),
	})
	req, e := http.NewRequest(http.MethodPost, "https://api.mch.weixin.qq.com"+path, bytes.NewReader(raw))
	if e != nil {
		return Checkout{}, e
	}
	nonce, ts := rand.Text(), strconv.FormatInt(time.Now().Unix(), 10)
	sig, e := sign(g.Private, "POST\n"+path+"\n"+ts+"\n"+nonce+"\n"+string(raw)+"\n")
	if e != nil {
		return Checkout{}, e
	}
	req.Header.Set("Authorization", fmt.Sprintf(`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`, g.Merchant, nonce, ts, g.Serial, sig))
	req.Header.Set("Wechatpay-Serial", g.KeyID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	result, h, e := g.send(ctx, req)
	if e != nil {
		return Checkout{}, e
	}
	if !g.wechatSignature(h, result) {
		return Checkout{}, ErrInvalid
	}
	var res struct {
		Code string `json:"code_url"`
	}
	if json.Unmarshal(result, &res) != nil || !strings.HasPrefix(res.Code, "weixin://wxpay/") || len(res.Code) > 1024 {
		return Checkout{}, ErrInvalid
	}
	return Checkout{Reference: o.ID, QR: res.Code}, nil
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
	if json.Unmarshal(plain, &tx) != nil || tx.App != g.App || tx.Merchant != g.Merchant || tx.Status != "SUCCESS" || tx.Trade != "NATIVE" || tx.Money.Currency != "CNY" {
		return Receipt{}, ErrInvalid
	}
	return Receipt{ID: tx.Order, Cents: tx.Money.Total, Transaction: tx.Transaction, Reference: tx.Order}, nil
}
