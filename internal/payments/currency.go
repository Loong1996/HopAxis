package payments

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Scale is the channel's checkout precision, not its bank payout precision.
// Only these explicitly supported presentment currencies can reach a gateway.
func Scale(kind, currency string) (int, bool) {
	if currency == "" || currency == "CNY" {
		return 2, true
	}
	if kind != "paypal" && kind != "stripe" {
		return 0, false
	}
	switch currency {
	case "USD", "EUR", "GBP", "CAD", "AUD", "BRL", "CZK", "DKK", "HKD", "ILS", "MYR", "MXN", "NZD", "NOK", "PHP", "PLN", "SGD", "SEK", "CHF", "THB":
		return 2, true
	case "JPY":
		return 0, true
	case "HUF", "TWD":
		if kind == "paypal" {
			return 0, true
		}
		return 2, true
	case "BIF", "CLP", "DJF", "GNF", "KMF", "KRW", "MGA", "PYG", "RWF", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0, kind == "stripe"
	case "AED", "BGN", "COP", "EGP", "IDR", "INR", "KES", "LKR", "MAD", "NGN", "PEN", "PKR", "QAR", "RON", "SAR", "TRY", "ZAR":
		return 2, kind == "stripe"
	}
	return 0, false
}
func ValidProduct(s string) bool {
	return utf8.ValidString(s) && len(s) <= 96 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "&=<>") && strings.IndexFunc(s, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }) < 0
}
func (o Order) minutes() int {
	if o.Minutes == 0 {
		return 30
	}
	return o.Minutes
}
func (o Order) alipayTimeout() string { return strconv.Itoa(o.minutes()) + "m" }
func (o Order) description() string {
	if o.Product != "" {
		return o.Product
	}
	if o.Subscription {
		return "HopAxis subscription"
	}
	return "HopAxis account credit"
}
func (o Order) currency() string {
	if o.Currency == "" {
		return "CNY"
	}
	return o.Currency
}
func moneyFor(value int64, scale int) string {
	if scale == 0 {
		return strconv.FormatInt(value, 10)
	}
	return fmt.Sprintf("%d.%02d", value/100, value%100)
}
func ppAmount(v ppMoney) int64 {
	scale, allowed := Scale("paypal", v.Currency)
	if !allowed || v.Currency == "" {
		return -1
	}
	if scale == 2 {
		return amount(v.Value)
	}
	if len(v.Value) == 0 || len(v.Value) > 9 || strings.Trim(v.Value, "0123456789") != "" {
		return -1
	}
	n, err := strconv.ParseInt(v.Value, 10, 64)
	if err != nil {
		return -1
	}
	return n
}
func (r Receipt) CurrencyCode() string {
	if r.Currency == "" {
		return "CNY"
	}
	return r.Currency
}
func supportedScene(kind, scene string) bool {
	if scene == "" {
		return true
	}
	switch kind {
	case "alipay":
		return scene == "page" || scene == "wap" || scene == "qr"
	case "wechat":
		return scene == "native" || scene == "h5"
	case "epay":
		return scene == "redirect" || scene == "api"
	default:
		return scene == "hosted"
	}
}

func Currencies(kind string) []string {
	var supported []string
	for _, code := range strings.Fields("CNY USD EUR GBP JPY CAD AUD BRL CZK DKK HKD HUF ILS MYR MXN NZD NOK PHP PLN SGD SEK CHF TWD THB BIF CLP DJF GNF KMF KRW MGA PYG RWF VND VUV XAF XOF XPF AED BGN COP EGP IDR INR KES LKR MAD NGN PEN PKR QAR RON SAR TRY ZAR") {
		if _, ok := Scale(kind, code); ok {
			supported = append(supported, code)
		}
	}
	return supported
}
