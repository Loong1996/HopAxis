package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const stripeAPI = "https://api.stripe.com/v1"

type stripeSession struct {
	ID       string            `json:"id"`
	Expires  int64             `json:"expires_at"`
	URL      string            `json:"url"`
	Live     *bool             `json:"livemode"`
	Client   string            `json:"client_reference_id"`
	Metadata map[string]string `json:"metadata"`
	Payment  string            `json:"payment_intent"`
	Total    int64             `json:"amount_total"`
	Currency string            `json:"currency"`
	Status   string            `json:"status"`
	Mode     string            `json:"mode"`
	Paid     string            `json:"payment_status"`
}

func (g Gateway) stripeMerchant(ctx context.Context) error {
	var acct struct {
		ID string `json:"id"`
	}
	if err := g.do(ctx, "GET", stripeAPI+"/account", g.Secret, nil, "", "", &acct); err != nil {
		return err
	}
	if acct.ID != g.Merchant {
		return ErrInvalid
	}
	return nil
}

func (g Gateway) stripeCheckout(ctx context.Context, o Order) (Checkout, error) {
	if err := g.stripeMerchant(ctx); err != nil {
		return Checkout{}, err
	}
	currency := strings.ToLower(o.currency())
	form := url.Values{
		"mode":                                          {"payment"},
		"client_reference_id":                           {o.ID},
		"metadata[hopaxis_order]":                       {o.ID},
		"success_url":                                   {g.Origin + "/pay?order=" + o.ID},
		"cancel_url":                                    {g.Origin + "/pay"},
		"line_items[0][quantity]":                       {"1"},
		"line_items[0][price_data][currency]":           {currency},
		"line_items[0][price_data][unit_amount]":        {strconv.FormatInt(o.Cents, 10)},
		"line_items[0][price_data][product_data][name]": {o.description()},
		"adaptive_pricing[enabled]":                     {"false"},
	}
	var session stripeSession
	err := g.do(ctx, "POST", stripeAPI+"/checkout/sessions", g.Secret, []byte(form.Encode()), "application/x-www-form-urlencoded", o.ID, &session)
	if err != nil {
		return Checkout{}, err
	}
	if session.Live == nil || *session.Live != g.Live || session.Client != o.ID || session.Total != o.Cents || session.Currency != currency || !idPattern.MatchString(session.ID) || !checkoutURL(session.URL, "checkout.stripe.com") {
		return Checkout{}, ErrInvalid
	}
	return Checkout{URL: session.URL, Reference: session.ID, Expires: session.Expires}, nil
}

func (g Gateway) stripeVerify(ctx context.Context, h http.Header, data []byte) (Receipt, error) {
	var ts string
	var sigs []string
	for part := range strings.SplitSeq(h.Get("Stripe-Signature"), ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			if ts != "" {
				return Receipt{}, ErrInvalid
			}
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if !fresh(ts) {
		return Receipt{}, ErrInvalid
	}
	mac := hmac.New(sha256.New, []byte(g.Webhook))
	mac.Write([]byte(ts + "."))
	mac.Write(data)
	authenticated := false
	for _, s := range sigs {
		raw, err := hex.DecodeString(s)
		if err == nil && hmac.Equal(raw, mac.Sum(nil)) {
			authenticated = true
			break
		}
	}
	if !authenticated {
		return Receipt{}, ErrInvalid
	}
	var ev struct {
		Type    string `json:"type"`
		Live    *bool  `json:"livemode"`
		Account string `json:"account"`
		Data    struct {
			Object stripeSession `json:"object"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &ev) != nil || ev.Live == nil || *ev.Live != g.Live || (ev.Account != "" && ev.Account != g.Merchant) {
		return Receipt{}, ErrInvalid
	}
	if ev.Type != "checkout.session.completed" && ev.Type != "checkout.session.async_payment_succeeded" {
		return Receipt{}, ErrIgnore
	}
	s := ev.Data.Object
	if !orderPattern.MatchString(s.Metadata["hopaxis_order"]) {
		return Receipt{}, ErrIgnore
	}
	if _, ok := Scale(g.Kind, strings.ToUpper(s.Currency)); !ok || s.Currency == "" || s.Currency != strings.ToLower(s.Currency) || !idPattern.MatchString(s.ID) || s.Client != s.Metadata["hopaxis_order"] || s.Live == nil || *s.Live != g.Live || s.Mode != "payment" {
		return Receipt{}, ErrInvalid
	}
	if s.Paid != "paid" {
		return Receipt{}, ErrPending
	}
	if err := g.stripeMerchant(ctx); err != nil {
		return Receipt{}, err
	}
	// Signed webhook identifies a session. Fetch that session from the merchant
	// account itself and require the captured transaction and amount to match.
	var actual stripeSession
	if err := g.do(ctx, "GET", stripeAPI+"/checkout/sessions/"+s.ID, g.Secret, nil, "", "", &actual); err != nil {
		return Receipt{}, err
	}
	if actual.ID != s.ID || actual.Live == nil || *actual.Live != g.Live || actual.Metadata["hopaxis_order"] != s.Client || actual.Client != s.Client || actual.Payment != s.Payment || actual.Total != s.Total || actual.Currency != s.Currency || actual.Mode != "payment" || actual.Paid != "paid" || actual.Status != "complete" || !strings.HasPrefix(actual.Payment, "pi_") {
		return Receipt{}, ErrInvalid
	}
	return Receipt{Currency: strings.ToUpper(s.Currency), ID: s.Client, Cents: s.Total, Transaction: s.Payment, Reference: s.ID}, nil
}
