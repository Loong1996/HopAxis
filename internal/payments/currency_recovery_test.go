package payments

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// No connection leaves the process. Use one currency for the checkout and
// require the order and final capture to independently agree on it.
func TestPayPalForeignReadOnlyRecovery(t *testing.T) {
	for _, currency := range []string{"USD", "JPY", "TWD"} {
		t.Run(currency, func(t *testing.T) {
			g := Gateway{Kind: "paypal", Origin: "https://panel.test", Channel: Channel{Merchant: "seller", App: "app", Secret: "local", Webhook: "fixture"}}
			o := Order{ID: NewID(), Cents: 155, Currency: currency, Reference: "order-1", Scene: "hosted"}
			want := "155"
			if currency == "USD" {
				want = "1.55"
			}
			fault := ""
			reads := 0
			g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api-m.sandbox.paypal.com" {
					t.Fatal("unexpected host")
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/oauth2/token":
					return response(map[string]string{"access_token": "local"}), nil
				case "POST /v2/checkout/orders":
					var input ppOrder
					if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Units) != 1 || input.Units[0].Amount.Value != want || input.Units[0].Amount.Currency != currency {
						t.Fatal("amount or currency lost")
					}
					return response(map[string]any{"id": o.Reference, "links": []map[string]string{{"rel": "approve", "href": "https://www.sandbox.paypal.com/checkout"}}}), nil
				case "GET /v2/checkout/orders/order-1":
					reads++
					amount := ppMoney{currency, want}
					copied := amount
					state := "COMPLETED"
					switch fault {
					case "approved":
						state = "APPROVED"
					case "currency":
						copied.Currency = "CNY"
					case "precision":
						copied.Value = want + ".00"
					case "amount":
						copied.Value = "1"
					}
					unit := map[string]any{"invoice_id": o.ID, "reference_id": o.ID, "payee": map[string]string{"merchant_id": g.Merchant}, "amount": amount,
						"payments": map[string]any{"captures": []map[string]any{{"status": "COMPLETED", "id": "capture", "final_capture": true, "amount": copied}}}}
					return response(map[string]any{"id": o.Reference, "intent": "CAPTURE", "status": state, "purchase_units": []any{unit}}), nil
				default:
					t.Fatal("a read-only inquiry attempted to authorize or capture a payment")
				}
				return nil, ErrRemote
			})
			if _, e := g.Create(t.Context(), o); e != nil {
				t.Fatal(e)
			}
			for _, fault = range []string{"approved", "currency", "precision", "amount", ""} {
				r, e := g.Query(t.Context(), o)
				if fault == "approved" && !errors.Is(e, ErrPending) {
					t.Fatal(e)
				}
				if (e == nil) != (fault == "") || e == nil && (r.CurrencyCode() != currency || r.Cents != 155) {
					t.Fatal(fault, e)
				}
			}
			if reads != 5 {
				t.Fatal(reads)
			}
		})
	}
}
func TestStripeForeignCheckoutScale(t *testing.T) {
	g := Gateway{Kind: "stripe", Origin: "https://panel.test", Channel: Channel{Merchant: "acct_user", App: "test", Secret: "sk_test_mock", Webhook: "whsec_mock"}}
	o := Order{ID: NewID(), Cents: 155, Currency: "JPY", Scene: "hosted"}
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.stripe.com" {
			t.Fatal("unexpected origin")
		}
		if r.URL.Path == "/v1/account" {
			return response(map[string]string{"id": g.Merchant}), nil
		}
		if r.Method != "POST" || r.URL.Path != "/v1/checkout/sessions" || r.ParseForm() != nil || r.FormValue("line_items[0][price_data][currency]") != "jpy" || r.FormValue("line_items[0][price_data][unit_amount]") != "155" {
			t.Fatal("wrong presentation currency or amount")
		}
		return response(stripeSession{ID: "cs_test_demo", Live: new(false), URL: "https://checkout.stripe.com/pay", Client: o.ID, Total: o.Cents, Currency: strings.ToLower(o.Currency)}), nil
	})
	if _, e := g.Create(t.Context(), o); e != nil {
		t.Fatal(e)
	}
	o.Currency = "ZZZ"
	if _, e := g.Create(t.Context(), o); e == nil {
		t.Fatal("unsupported currency opened a checkout")
	}
}
