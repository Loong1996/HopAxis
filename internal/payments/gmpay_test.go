package payments

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"
)

func gmTestGateway() Gateway {
	return Gateway{Kind: "usdt_tron", Origin: "https://panel.invalid",
		Channel: Channel{Merchant: "1000", Secret: "local-only-merchant-credential", Live: true, CallbackVersion: 2, Endpoint: "https://cashier.invalid"}}
}

func TestGMPayMerchantAndSignature(t *testing.T) {
	// Epusdt wiki/API.md, "GMPay 签名", independent upstream test vector.
	f := map[string]any{"amount": 100, "currency": "cny", "name": "VIP", "network": "tron",
		"notify_url": "https://merchant.example/notify", "order_id": "ORD202605230001", "pid": "1000",
		"redirect_url": "https://merchant.example/return", "token": "usdt", "signature": "ignored", "empty": ""}
	if got := gmSign(f, "epusdt_secret_key"); got != "6f874b1919d95081835e2809b620e354a5866f5a6dbb2e432d1627f1eb10059d" {
		t.Fatal(got)
	}
	g := gmTestGateway()
	for _, network := range []string{"tron", "ethereum", "polygon", "binance", "aptos", "solana", "plasma"} {
		other := g
		other.Kind = "usdt_" + network
		if !other.valid() || other.USDTNetwork() != network || (other.Identity() == g.Identity()) != (network == "tron") {
			t.Fatal(network)
		}
	}
	for _, change := range []func(*Gateway){
		func(g *Gateway) { g.Kind = "usdt" },
		func(g *Gateway) { g.Kind = "usdt_unknown" },
		func(g *Gateway) { g.CallbackVersion = 1 },
		func(g *Gateway) { g.CallbackVersion = 0 },
		func(g *Gateway) { g.Secret = "" },
		func(g *Gateway) { g.Live = false },
		func(g *Gateway) { g.Endpoint = "http://cashier.invalid" },
		func(g *Gateway) { g.Endpoint = "https://example.invalid/foo" },
		func(g *Gateway) { g.Method = "md5" },
		func(g *Gateway) { g.Private = "unexpected" },
	} {
		bad := g
		change(&bad)
		if bad.valid() {
			t.Error("accepted invalid GMPay configuration")
		}
	}
}

func TestGMPayCheckout(t *testing.T) {
	g := gmTestGateway()
	o := Order{ID: NewID(), Cents: 1050}
	now := time.Now().Unix()
	q := gmQuote{Order: o.ID, Trade: "123456789", Currency: "CNY", Amount: "10.50", Token: "USDT",
		Actual: "1.500070", Address: "TTestTronAddress001", Status: 1, Expires: now + 600,
		URL: g.Endpoint + "/pay/checkout-counter/123456789"}
	cashier := q
	cashier.Network = "tron"
	cashier.Type = "gmpay"
	cashier.Expires *= 1000
	cashier.Actual = "1.50007"
	var alter func(*gmQuote, *gmQuote)
	calls := 0
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "cashier.invalid" || r.URL.Scheme != "https" {
			t.Fatal(r.URL)
		}
		a, b := q, cashier
		if alter != nil {
			alter(&a, &b)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /payments/gmpay/v1/order/create-transaction":
			raw, _ := io.ReadAll(r.Body)
			var f map[string]any
			if json.Unmarshal(raw, &f) != nil || f["network"] != "tron" || f["amount"] != 10.5 || f["currency"] != "cny" ||
				f["token"] != "usdt" || f["callback_version"] != float64(2) || f["pid"] != "1000" || f["order_id"] != o.ID ||
				f["notify_url"] != g.hook() || f["redirect_url"] != g.Origin+"/pay?order="+o.ID ||
				f["signature"] != gmSign(f, g.Secret) || strings.Contains(string(raw), g.Secret) {
				t.Fatal("bad order")
			}
			return response(map[string]any{"status_code": 200, "data": a}), nil
		case "GET /pay/checkout-counter-resp/123456789":
			return response(map[string]any{"status_code": 200, "data": b}), nil
		default:
			t.Fatal(r.URL)
		}
		return nil, ErrInvalid
	})
	ctx := context.Background()
	if _, e := g.Create(ctx, Order{ID: o.ID, Cents: 1}); e == nil || calls != 0 {
		t.Fatal("1 cent")
	}
	result, e := g.Create(ctx, o)
	if e != nil || calls != 2 || result.URL != q.URL || result.Expires != q.Expires || result.USDT != "1.50007" || result.Reference != gmReference("tron", q.Trade, q.Address, result.USDT) {
		t.Fatal(result, e)
	}
	o.Inline = true
	if _, err := g.Create(ctx, o); err == nil {
		t.Fatal("accepted invalid inline address")
	}
	q.Address = "TBXSw8fM4jpQkGc6zZjsVABFpVN7UvXPdV"
	cashier.Address = q.Address
	q.Version = json.RawMessage("2")
	inline, err := g.Create(ctx, o)
	if err != nil || inline.URL != "" || inline.Address != q.Address || inline.USDT != "1.50007" {
		t.Fatal(inline, err)
	}
	for _, alter = range []func(*gmQuote, *gmQuote){
		func(a, b *gmQuote) { a.Version = json.RawMessage("1") },
		func(a, b *gmQuote) { b.Version = json.RawMessage("null") },
		func(a, b *gmQuote) { b.Order = NewID() },
		func(a, b *gmQuote) { a.Actual, b.Actual = "1.0000001", "1.0000001" },
		func(a, b *gmQuote) { a.Address, b.Address = q.Address[:33]+"X", q.Address[:33]+"X" },
		func(a, b *gmQuote) { a.URL = "https://other.invalid/pay/checkout-counter/123456789" },
		func(a, b *gmQuote) { a.Order = NewID() },
		func(a, b *gmQuote) { a.Expires = now - 1 },
		func(a, b *gmQuote) { a.Amount = "10.51" },
		func(a, b *gmQuote) { a.Currency = "USD" },
		func(a, b *gmQuote) { a.Token = "USDC" },
		func(a, b *gmQuote) { a.Actual = "0" },
		func(a, b *gmQuote) { a.Trade = "../" },
		func(a, b *gmQuote) { b.Network = "polygon" },
		func(a, b *gmQuote) { b.Actual = "1.500071" },
		func(a, b *gmQuote) { b.Address = "other" },
		func(a, b *gmQuote) { b.Status = 4 },
		func(a, b *gmQuote) { b.Expires /= 1000 },
	} {
		if _, e := g.Create(ctx, o); e == nil {
			t.Error("bad checkout accepted")
		}
	}
}

func TestGMPayInlineNetworks(t *testing.T) {
	g := gmTestGateway()
	address := "0x" + strings.Repeat("11", 20)
	for _, network := range []string{"ethereum", "polygon", "binance", "plasma", "tron", "solana", "aptos", "unknown"} {
		g.Kind = "usdt_" + network
		evm := network == "ethereum" || network == "polygon" || network == "binance" || network == "plasma"
		if g.ValidInlineQuote(address, "1.50007") != evm || g.ValidInlineQuote(address, "0") ||
			g.ValidInlineQuote(address, "1e-2") || g.ValidInlineQuote("0x"+strings.Repeat("00", 20), "2") ||
			g.ValidInlineQuote(address, "1.000000000000000001") != (network == "binance") {
			t.Fatal(network)
		}
	}
}

func TestGMPayCallback(t *testing.T) {
	g := gmTestGateway()
	f := map[string]any{"pid": g.Merchant, "order_id": NewID(), "trade_id": "123456", "amount": json.Number("10.5"), "actual_amount": json.Number("1.50007"),
		"network": "tron", "receive_address": "TTestTronAddress001", "token": "USDT", "status": 2, "block_transaction_id": strings.Repeat("AB", 32)}
	signBody := func(f map[string]any) string {
		f["signature"] = gmSign(f, g.Secret)
		raw, _ := json.Marshal(f)
		return string(raw)
	}
	verify := func(body string) (Receipt, error) { return g.Verify(context.Background(), nil, []byte(body)) }
	valid := signBody(f)
	r, e := verify(strings.Replace(valid, "10.5", "10.50", 1))
	if e != nil || r.ID != f["order_id"] || r.Cents != 1050 || r.Transaction != strings.Repeat("ab", 32) ||
		r.Reference != gmReference("tron", "123456", "TTestTronAddress001", "1.50007") {
		t.Fatal(e, r)
	}
	versioned := maps.Clone(f)
	versioned["callback_version"] = 2
	if _, e = verify(signBody(versioned)); e != nil {
		t.Fatal("signed explicit v2 callback rejected")
	}
	versioned["callback_version"] = 1
	if _, e = verify(signBody(versioned)); e == nil {
		t.Fatal("downgrade accepted")
	}
	for _, bad := range []string{valid + "{}", `{"pid":"1000",` + valid[1:], strings.Replace(valid, "10.5", "10.51", 1),
		strings.Replace(valid, "10.5", `"10.5"`, 1), strings.Replace(valid, `"network":"tron",`, "", 1), strings.Replace(valid, "network", "Network", 1)} {
		if _, e = verify(bad); e == nil {
			t.Error("invalid payload")
		}
	}
	for k, v := range map[string]any{"pid": "1001", "network": "ethereum", "token": "USDC", "amount": json.Number("10.501"),
		"status": 5, "block_transaction_id": "fake", "actual_amount": 0, "order_id": "bad", "extra": "unexpected"} {
		changed := maps.Clone(f)
		changed[k] = v
		if _, e = verify(signBody(changed)); e == nil {
			t.Error("accepted signed mismatch", k)
		}
	}
	for _, status := range []int{1, 3, 4, 5, 6} {
		changed := maps.Clone(f)
		changed["status"] = status
		if _, e = verify(signBody(changed)); e == nil {
			t.Error("accepted status", status)
		}
	}
	for _, network := range []string{"polygon", "ethereum", "binance", "plasma", "aptos", "solana"} {
		g.Kind = "usdt_" + network
		changed := maps.Clone(f)
		changed["network"] = network
		changed["block_transaction_id"] = "0x" + strings.Repeat("AB", 32)
		want := strings.Repeat("ab", 32)
		if network == "solana" {
			want = strings.Repeat("Hb", 44)
			changed["block_transaction_id"] = want
		}
		if got, e := verify(signBody(changed)); e != nil || got.Transaction != want || got.Reference == r.Reference {
			t.Error("network-specific transaction", network, e)
		}
	}
}
