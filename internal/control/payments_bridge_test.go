package control

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

func TestPaymentBridgeRequiresMatchingQuery(t *testing.T) {
	f := newDirectSite(t, true)
	old := panelPaymentTransport
	defer func() { panelPaymentTransport = old }()
	var calls atomic.Int32
	var state atomic.Int32
	sign := func(v url.Values) url.Values {
		v.Set("sign_type", "RSA")
		v.Set("timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		var pairs []string
		for k, values := range v {
			if k != "sign_type" {
				pairs = append(pairs, k+"="+values[0])
			}
		}
		slices.Sort(pairs)
		hash := sha256.Sum256([]byte(strings.Join(pairs, "&")))
		sig, e := rsa.SignPKCS1v15(rand.Reader, f.signer, crypto.SHA256, hash[:])
		if e != nil {
			panic(e)
		}
		v.Set("sign", base64.StdEncoding.EncodeToString(sig))
		return v
	}
	panelPaymentTransport = localAliTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Host != "bridge.invalid" || r.ParseForm() != nil || r.FormValue("sign") == "" {
			return nil, fmt.Errorf("unexpected bridge request")
		}
		v := url.Values{"code": {"0"}, "pid": {"1002"}, "type": {"alipay"}, "out_trade_no": {r.FormValue("out_trade_no")}, "trade_no": {"commerce22"}, "money": {"1.00"}, "cid": {"26"}}
		switch r.URL.Path {
		case "/api/pay/create":
			if r.FormValue("cid") != "26" {
				return nil, fmt.Errorf("missing route")
			}
			v.Set("pay_type", "qrcode")
			v.Set("pay_info", "https://qr.alipay.com/demo")
		case "/api/pay/query":
			calls.Add(1)
			v.Set("status", "1")
			switch state.Load() {
			case 0:
				v.Set("status", "0")
			case 1:
				v.Set("trade_no", "different")
			}
		default:
			return nil, fmt.Errorf("unexpected bridge operation")
		}
		values := map[string]string{}
		for k, vals := range sign(v) {
			values[k] = vals[0]
		}
		raw, _ := json.Marshal(values)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})
	cfg, e := paymentConfig(f.db)
	settlementCheck(t, e)
	channel := payments.Channel{Merchant: "1002", Method: "alipay", CID: "26", Bridge: true, Endpoint: "https://bridge.invalid", Private: f.gateway.Private, Public: f.gateway.Public, Live: true}
	update := map[string]any{"revision": cfg.Revision, "confirm": true, "origin": "https://panel.test", "channel": channel}
	inventoryPost(t, f.admin, "/payments/merchants/epay", update, 200)
	settings := map[string]any{"revision": cfg.Revision + 1, "enabled": []string{"alipay", "epay"}, "min_cents": 1, "max_cents": 5000, "terms": map[string]paymentTariff{"epay": {Scenes: []string{"api"}}}, "routes": map[string]string{"alipay": "epay"}}
	inventoryPost(t, f.admin, "/payments/settings", settings, 200)
	in := checkoutRequest{Kind: "alipay", Request: identity.Random(), Cents: 100, Account: f.user}
	inventoryPost(t, f.alice, "/pay/preview", in, 409)
	in.Kind = "epay"
	in.Scene = "api"
	in.Quote = accessRead[checkoutPreview](t, inventoryPost(t, f.alice, "/pay/preview", in, 200)).Quote
	id := f.order(t, f.alice, in)
	f.alice.call(t, "GET /pay/orders/"+id+"/qr", "", 200)
	update["revision"] = cfg.Revision + 2
	inventoryPost(t, f.admin, "/payments/merchants/epay", update, 409)
	hook := func(v url.Values, want int) {
		res, e := f.alice.http.Post(f.alice.base+"/pay/hook/epay", "application/x-www-form-urlencoded", strings.NewReader(v.Encode()))
		settlementCheck(t, e)
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(res.StatusCode, want)
		}
	}
	v := url.Values{"out_trade_no": {id}, "pid": {"1002"}, "type": {"alipay"}, "cid": {"26"}, "trade_status": {"TRADE_SUCCESS"}, "trade_no": {"commerce22"}, "money": {"1.00"}}
	v.Set("sign_type", "MD5")
	hook(v, 400)
	sign(v)
	authentic := v.Get("sign")
	v.Set("sign", "invalid")
	hook(v, 400)
	if calls.Load() != 0 {
		t.Fatal("unsigned callback triggered merchant query")
	}
	v.Set("sign", authentic)
	hook(v, 503)
	state.Store(1)
	hook(v, 400)
	f.expect(t, 0, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	state.Store(2)
	hook(v, 200)
	hook(v, 200)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE ref=? AND delta=100", "payment/epay/"+id)
	f.alice.call(t, "GET /pay/orders/"+id+"/qr", "", 404)
}
