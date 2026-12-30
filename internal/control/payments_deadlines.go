package control

import (
	"encoding/json"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

// A nil CloseAt denotes the pre-2.4 thirty-minute local close policy.
// A zero value is an explicit decision to retain the reservation.
func (d paymentDetail) deadline(created int64) int64 {
	if d.CloseAt == nil {
		return created + 1800
	}
	return *d.CloseAt
}
func earlierDeadline(a, b int64) int64 {
	if a == 0 {
		return b
	}
	if b == 0 {
		return a
	}
	return min(a, b)
}
func (d paymentDetail) due(created, now int64) bool {
	at := d.deadline(created)
	return at > 0 && now >= at
}
func (d paymentDetail) archivedOrExpired(created, now int64) bool {
	return d.Archived || d.due(created, now) || d.Expires > 0 && now >= d.Expires
}

// Both order JSON and the image endpoint pass through the same policy.
func (o *paymentOrder) presentCheckout(owner bool, d paymentDetail, cfg paymentSettings, g payments.Gateway, merchant string, now int64) {
	raw, qr := o.URL, o.QR
	o.URL, o.QR = "", false
	if !owner || o.Status != "pending" || cfg.Active[o.Provider] != merchant || g.Identity() != merchant || g.Live != o.Live || d.Merchant != "" && d.Merchant != merchant || d.archivedOrExpired(o.Created, now) {
		return
	}
	until := earlierDeadline(d.deadline(o.Created), d.Expires)
	if o.Network == "" {
		o.URL, o.QR = raw, qr
		if raw != "" || qr {
			o.Expires = until
		}
		return
	}
	var quote paymentQuote
	if json.Unmarshal([]byte(raw), &quote) != nil || quote.Expires <= now || quote.USDT == "" || d.USDT != "" && d.USDT != quote.USDT {
		return
	}
	if quote.Address == "" && quote.URL != "" {
		o.URL = quote.URL
	} else if quote.Version == 2 && quote.URL == "" && cfg.Inline[o.Provider] == merchant && g.ValidInlineQuote(quote.Address, quote.USDT) {
		if d.CloseAt != nil && !g.MatchesQuote(d.QuoteReference, quote.Trade, quote.Address, quote.USDT) {
			return
		}
		o.Address, o.QR = quote.Address, true
	} else {
		return
	}
	o.USDT, o.Expires = quote.USDT, earlierDeadline(until, quote.Expires)
}
