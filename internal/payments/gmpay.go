package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"time"
)

// One provider per network. The existing provider + order + merchant binding
// therefore pins the selected network across retries, restarts and callbacks.
func (g Gateway) USDTNetwork() string {
	network, ok := strings.CutPrefix(g.Kind, "usdt_")
	if ok {
		switch network {
		case "tron", "ethereum", "binance", "polygon", "solana", "aptos", "plasma":
			return network
		}
	}
	return ""
}

var (
	gmDecimal = regexp.MustCompile(`^[0-9]{1,14}(\.[0-9]{1,18})?$`)
	gmHash    = regexp.MustCompile(`^(0x)?[0-9a-fA-F]{64}$`)
	gmSolana  = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{64,88}$`)
)

// Inline checkout is opt-in for each supported network.
func (g Gateway) CanInline() bool {
	switch g.USDTNetwork() {
	case "tron", "ethereum", "binance", "polygon", "plasma", "aptos", "solana":
		return g.CallbackVersion == 2 && g.valid()
	}
	return false
}

func decodeBase58(address string) []byte {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	var n big.Int
	for _, c := range address {
		digit := strings.IndexRune(alphabet, c)
		if digit < 0 {
			return nil
		}
		n.Mul(&n, big.NewInt(58)).Add(&n, big.NewInt(int64(digit)))
	}
	return append(make([]byte, len(address)-len(strings.TrimLeft(address, "1"))), n.Bytes()...)
}

func validTronAddress(address string) bool {
	if len(address) != 34 || address[0] != 'T' {
		return false
	}
	b := decodeBase58(address)
	if len(b) != 25 || b[0] != 0x41 || bytes.Equal(b[1:21], make([]byte, 20)) {
		return false
	}
	digest := sha256.Sum256(b[:21])
	check := sha256.Sum256(digest[:])
	return bytes.Equal(b[21:], check[:4])
}

// Recheck the stored quote as well as the merchant response before display.
// Keep decimal strings exact. Never round a merchant quote to fit a network.
func (g Gateway) ValidInlineQuote(address, actual string) bool {
	if !g.CanInline() || actual == "" || actual == "0" || gmNumber(json.Number(actual)) != actual {
		return false
	}
	_, fraction, _ := strings.Cut(actual, ".")
	if len(fraction) > 6 && g.USDTNetwork() != "binance" {
		return false
	}
	if g.USDTNetwork() == "tron" {
		return validTronAddress(address)
	}
	size := 20
	switch g.USDTNetwork() {
	case "solana":
		if len(address) < 32 || len(address) > 44 {
			return false
		}
		key := decodeBase58(address)
		return len(key) == 32 && !bytes.Equal(key, make([]byte, 32))
	case "aptos":
		size = 32
	}
	if len(address) != 2+size*2 || !strings.HasPrefix(address, "0x") {
		return false
	}
	b, err := hex.DecodeString(address[2:])
	return err == nil && !bytes.Equal(b, make([]byte, size))
}

// The SDK signs decimal JSON numbers without trailing fractional zeros.
// Keep both the CNY price and the USDT quote out of floating-point arithmetic.
func gmNumber(n json.Number) string {
	s := n.String()
	if !gmDecimal.MatchString(s) || len(s) > 1 && s[0] == '0' && s[1] != '.' {
		return ""
	}
	if strings.Contains(s, ".") {
		s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// GMPay uses the sorted raw parameter string, not URL-encoded form data.
func gmSign[V any](fields map[string]V, secret string) string {
	var pairs []string
	for k, v := range fields {
		if k == "signature" || any(v) == nil {
			continue
		}
		if s := fmt.Sprint(v); s != "" {
			pairs = append(pairs, k+"="+s)
		}
	}
	sort.Strings(pairs)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.Join(pairs, "&")))
	return hex.EncodeToString(mac.Sum(nil))
}

// The callback has no currency. Pin the CNY price separately on the order,
// and commit to every quote field that must survive a hosted checkout.
func gmReference(network, trade, address, actual string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{
		"GMPay/2", network, "USDT", trade, address, actual,
	}, "\x00"))))
}

func (g Gateway) MatchesQuote(ref, trade, address, actual string) bool {
	return idPattern.MatchString(trade) && g.ValidInlineQuote(address, actual) && gmReference(g.USDTNetwork(), trade, address, actual) == ref
}

type gmQuote struct {
	Version  json.RawMessage `json:"callback_version,omitempty"`
	Trade    string          `json:"trade_id"`
	Order    string          `json:"order_id"`
	Amount   json.Number     `json:"amount"`
	Actual   json.Number     `json:"actual_amount"`
	Currency string          `json:"currency"`
	Address  string          `json:"receive_address"`
	Token    string          `json:"token"`
	Network  string          `json:"network"`
	Status   int             `json:"status"`
	Expires  int64           `json:"expiration_time"`
	URL      string          `json:"payment_url"`
	Type     string          `json:"payment_type"`
}

func (g Gateway) gmpayCheckout(ctx context.Context, o Order, network string) (Checkout, error) {
	if !g.valid() || o.Cents < 2 {
		return Checkout{}, ErrInvalid
	}
	fields := map[string]any{
		"pid": g.Merchant, "order_id": o.ID, "currency": "cny", "token": "usdt", "network": network,
		"amount": json.Number(gmNumber(json.Number(money(o.Cents)))), "callback_version": 2,
		"notify_url": g.hook(), "redirect_url": g.Origin + "/pay?order=" + o.ID,
	}
	fields["signature"] = gmSign(fields, g.Secret)
	body, err := json.Marshal(fields)
	if err != nil {
		return Checkout{}, ErrInvalid
	}
	type response struct {
		Code int     `json:"status_code"`
		Data gmQuote `json:"data"`
	}
	var created, cashier response
	if err = g.do(ctx, "POST", g.Endpoint+"/payments/gmpay/v1/order/create-transaction", "", body, "application/json", "", &created); err != nil {
		return Checkout{}, err
	}
	q := created.Data
	actual := gmNumber(q.Actual)
	if created.Code != 200 || q.Version != nil && string(q.Version) != "2" || q.Status != 1 || q.Order != o.ID || !idPattern.MatchString(q.Trade) ||
		q.Currency != "CNY" || amount(gmNumber(q.Amount)) != o.Cents || q.Token != "USDT" ||
		actual == "" || actual == "0" || !idPattern.MatchString(q.Address) || q.Network != "" && q.Network != network ||
		(q.URL != "" || !o.Inline) && q.URL != g.Endpoint+"/pay/checkout-counter/"+q.Trade || q.Expires <= time.Now().Unix() {
		return Checkout{}, ErrInvalid
	}
	// The documented create response omits network. Check the actual cashier
	// before disclosing the link. This public response can never settle an order.
	if err = g.do(ctx, "GET", g.Endpoint+"/pay/checkout-counter-resp/"+q.Trade, "", nil, "", "", &cashier); err != nil {
		return Checkout{}, err
	}
	c := cashier.Data
	if cashier.Code != 200 || c.Version != nil && string(c.Version) != "2" || c.Order != "" && c.Order != o.ID ||
		c.Trade != q.Trade || c.Status != 1 || c.Network != network || c.Type != "gmpay" ||
		c.Token != q.Token || c.Address != q.Address || c.Currency != q.Currency || gmNumber(c.Actual) != actual ||
		amount(gmNumber(c.Amount)) != o.Cents || c.Expires/1000 != q.Expires || q.Expires <= time.Now().Unix() {
		return Checkout{}, ErrInvalid
	}
	result := Checkout{QuoteTrade: q.Trade, URL: q.URL, Reference: gmReference(network, q.Trade, q.Address, actual), USDT: actual, Expires: q.Expires}
	if o.Inline {
		if !g.ValidInlineQuote(q.Address, actual) {
			return Checkout{}, ErrInvalid
		}
		result.Address, result.URL = q.Address, ""
	}
	return result, nil
}

// Accept only the flat v2 schema. Gateways may additionally echo the
// signed numeric version. Reject duplicate keys and case aliases.
func gmCallback(raw []byte) (map[string]string, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, ErrInvalid
	}
	const required = 11
	expected := required
	fields := make(map[string]string, required)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != "" {
			return nil, ErrInvalid
		}
		v, err := d.Token()
		if err != nil {
			return nil, ErrInvalid
		}
		switch name {
		case "callback_version":
			if n, ok := v.(json.Number); !ok || n != "2" {
				return nil, ErrInvalid
			}
			fields[name] = "2"
			expected++
		case "amount", "actual_amount", "status":
			n, ok := v.(json.Number)
			if !ok || name == "status" && n != "2" {
				return nil, ErrInvalid
			}
			fields[name] = gmNumber(n)
			if fields[name] == "" {
				return nil, ErrInvalid
			}
		case "pid", "trade_id", "order_id", "receive_address", "token", "network", "block_transaction_id", "signature":
			s, ok := v.(string)
			if !ok || !idPattern.MatchString(s) {
				return nil, ErrInvalid
			}
			fields[name] = s
		default:
			return nil, ErrInvalid
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(fields) != expected {
		return nil, ErrInvalid
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrInvalid
	}
	return fields, nil
}

func (g Gateway) gmpayVerify(raw []byte, network string) (Receipt, error) {
	f, err := gmCallback(raw)
	if err != nil || !g.valid() || f["pid"] != g.Merchant || f["network"] != network || f["token"] != "USDT" ||
		!hmac.Equal([]byte(f["signature"]), []byte(gmSign(f, g.Secret))) {
		return Receipt{}, ErrInvalid
	}
	tx := f["block_transaction_id"]
	if network == "solana" {
		if !gmSolana.MatchString(tx) {
			return Receipt{}, ErrInvalid
		}
	} else {
		if !gmHash.MatchString(tx) {
			return Receipt{}, ErrInvalid
		}
		tx = strings.ToLower(strings.TrimPrefix(tx, "0x"))
	}
	actual := f["actual_amount"]
	cents := amount(f["amount"])
	if actual == "0" || cents < 2 {
		return Receipt{}, ErrInvalid
	}
	return Receipt{ID: f["order_id"], Cents: cents, Transaction: tx,
		Reference: gmReference(network, f["trade_id"], f["receive_address"], actual)}, nil
}
