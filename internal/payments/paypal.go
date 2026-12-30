package payments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ppMoney struct {
	Currency string `json:"currency_code"`
	Value    string `json:"value"`
}
type ppOrder struct {
	ID     string                       `json:"id"`
	Status string                       `json:"status"`
	Intent string                       `json:"intent"`
	Links  []struct{ Rel, Href string } `json:"links"`
	Units  []struct {
		Ref     string  `json:"reference_id"`
		Invoice string  `json:"invoice_id"`
		Amount  ppMoney `json:"amount"`
		Payee   struct {
			Merchant string `json:"merchant_id"`
		} `json:"payee"`
		Payments struct {
			Captures []struct {
				ID     string  `json:"id"`
				Status string  `json:"status"`
				Amount ppMoney `json:"amount"`
				Final  bool    `json:"final_capture"`
			} `json:"captures"`
		} `json:"payments"`
	} `json:"purchase_units"`
}

func (g Gateway) ppHost() string {
	if g.Live {
		return "paypal.com"
	}
	return "sandbox.paypal.com"
}
func (g Gateway) ppAPI() string { return "https://api-m." + g.ppHost() }
func (g Gateway) ppToken(ctx context.Context) (string, error) {
	req, e := http.NewRequest("POST", g.ppAPI()+"/v1/oauth2/token", strings.NewReader("grant_type=client_credentials"))
	if e != nil {
		return "", ErrRemote
	}
	req.SetBasicAuth(g.App, g.Secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	raw, _, e := g.send(ctx, req)
	var body struct {
		Token string `json:"access_token"`
	}
	if e != nil || json.Unmarshal(raw, &body) != nil || body.Token == "" {
		return "", ErrRemote
	}
	return body.Token, nil
}

func (g Gateway) paypalCheckout(ctx context.Context, o Order) (Checkout, error) {
	token, e := g.ppToken(ctx)
	if e != nil {
		return Checkout{}, e
	}
	scale, _ := Scale(g.Kind, o.currency())
	purchase := map[string]any{"description": o.description(), "reference_id": o.ID, "invoice_id": o.ID,
		"payee": map[string]string{"merchant_id": g.Merchant}, "amount": ppMoney{o.currency(), moneyFor(o.Cents, scale)}}
	experience := map[string]string{"shipping_preference": "NO_SHIPPING", "user_action": "PAY_NOW", "return_url": g.Origin + "/pay?order=" + o.ID, "cancel_url": g.Origin + "/pay"}
	payload, _ := json.Marshal(map[string]any{"intent": "CAPTURE", "purchase_units": []any{purchase}, "payment_source": map[string]any{"paypal": map[string]any{"experience_context": experience}}})
	var order ppOrder
	e = g.do(ctx, "POST", g.ppAPI()+"/v2/checkout/orders", token, payload, "application/json", o.ID, &order)
	if e != nil {
		return Checkout{}, e
	}
	if !idPattern.MatchString(order.ID) {
		return Checkout{}, ErrInvalid
	}
	for _, link := range order.Links {
		if (link.Rel == "payer-action" || link.Rel == "approve") && checkoutURL(link.Href, "www."+g.ppHost()) {
			return Checkout{URL: link.Href, Reference: order.ID, Expires: time.Now().Unix() + 3*3600}, nil
		}
	}
	return Checkout{}, ErrInvalid
}
func (g Gateway) ppRead(ctx context.Context, token, ref string) (ppOrder, error) {
	var o ppOrder
	if !idPattern.MatchString(ref) {
		return o, ErrInvalid
	}
	err := g.do(ctx, "GET", g.ppAPI()+"/v2/checkout/orders/"+ref, token, nil, "", "", &o)
	if err != nil {
		return o, err
	}
	if o.ID != ref || o.Intent != "CAPTURE" || len(o.Units) != 1 {
		return o, ErrInvalid
	}
	u := o.Units[0]
	if u.Invoice != u.Ref || !orderPattern.MatchString(u.Ref) || u.Payee.Merchant != g.Merchant || ppAmount(u.Amount) <= 0 {
		return o, ErrInvalid
	}
	return o, nil
}
func ppCompleted(o ppOrder) (Receipt, error) {
	if o.Status != "COMPLETED" {
		return Receipt{}, ErrPending
	}
	unit := o.Units[0]
	if len(unit.Payments.Captures) != 1 {
		return Receipt{}, ErrInvalid
	}
	c := unit.Payments.Captures[0]
	cents := ppAmount(unit.Amount)
	if c.Status != "COMPLETED" || !c.Final || !idPattern.MatchString(c.ID) || c.Amount.Currency != unit.Amount.Currency || cents <= 0 || ppAmount(c.Amount) != cents {
		return Receipt{}, ErrInvalid
	}
	return Receipt{Currency: unit.Amount.Currency, ID: unit.Ref, Cents: cents, Transaction: c.ID, Reference: o.ID}, nil
}

// Capture is only invoked by the order owner explicitly confirming an approved
// checkout. Neither an unauthenticated redirect nor any webhook can debit a buyer.
func (g Gateway) Capture(ctx context.Context, o Order) (Receipt, error) {
	if g.Kind != "paypal" {
		return Receipt{}, ErrInvalid
	}
	token, e := g.ppToken(ctx)
	if e != nil {
		return Receipt{}, e
	}
	p, e := g.ppRead(ctx, token, o.Reference)
	if e != nil {
		return Receipt{}, e
	}
	if p.Units[0].Invoice != o.ID || p.Units[0].Amount.Currency != o.currency() || ppAmount(p.Units[0].Amount) != o.Cents {
		return Receipt{}, ErrInvalid
	}
	if p.Status == "APPROVED" {
		var result ppOrder
		e = g.do(ctx, "POST", g.ppAPI()+"/v2/checkout/orders/"+o.Reference+"/capture", token, []byte("{}"), "application/json", "cap-"+o.ID, &result)
		if e != nil {
			return Receipt{}, e
		}
		p, e = g.ppRead(ctx, token, o.Reference)
		if e != nil {
			return Receipt{}, e
		}
	}
	receipt, err := ppCompleted(p)
	if err == nil && (receipt.ID != o.ID || receipt.CurrencyCode() != o.currency() || receipt.Cents != o.Cents) {
		return Receipt{}, ErrInvalid
	}
	return receipt, err
}

func (g Gateway) paypalVerify(ctx context.Context, h http.Header, raw []byte) (Receipt, error) {
	var ev struct {
		Type     string `json:"event_type"`
		Resource struct {
			ID            string `json:"id"`
			Supplementary struct {
				Related struct {
					OrderID string `json:"order_id"`
				} `json:"related_ids"`
			} `json:"supplementary_data"`
		} `json:"resource"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return Receipt{}, ErrInvalid
	}
	if ev.Type != "PAYMENT.CAPTURE.COMPLETED" {
		return Receipt{}, ErrIgnore
	}
	tm, e := time.Parse(time.RFC3339Nano, h.Get("Paypal-Transmission-Time"))
	if e != nil || time.Since(tm).Abs() > 5*time.Minute {
		return Receipt{}, ErrInvalid
	}
	cert, e := url.Parse(h.Get("Paypal-Cert-Url"))
	if e != nil || cert.Scheme != "https" || cert.User != nil || (cert.Host != "api."+g.ppHost() && cert.Host != "api-m."+g.ppHost()) || !strings.HasPrefix(cert.Path, "/v1/notifications/certs/") {
		return Receipt{}, ErrInvalid
	}
	fields := map[string]any{"webhook_id": g.Webhook, "webhook_event": json.RawMessage(raw)}
	for _, name := range []string{"auth_algo", "cert_url", "transmission_id", "transmission_sig", "transmission_time"} {
		v := h.Get("Paypal-" + strings.ReplaceAll(name, "_", "-"))
		if v == "" {
			return Receipt{}, ErrInvalid
		}
		fields[name] = v
	}
	b, _ := json.Marshal(fields)
	token, e := g.ppToken(ctx)
	if e != nil {
		return Receipt{}, e
	}
	var verified struct {
		Status string `json:"verification_status"`
	}
	if e = g.do(ctx, "POST", g.ppAPI()+"/v1/notifications/verify-webhook-signature", token, b, "application/json", "", &verified); e != nil {
		return Receipt{}, e
	}
	if verified.Status != "SUCCESS" {
		return Receipt{}, ErrInvalid
	}
	o, e := g.ppRead(ctx, token, ev.Resource.Supplementary.Related.OrderID)
	if e != nil {
		return Receipt{}, e
	}
	r, e := ppCompleted(o)
	if e != nil {
		return Receipt{}, e
	}
	if ev.Resource.ID != r.Transaction {
		return Receipt{}, ErrInvalid
	}
	return r, nil
}
