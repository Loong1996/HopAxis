package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// 1 unit of the collection currency = Rate yuan. Both components of the
// surcharge are assessed in CNY fen before converting the total exactly once.
type paymentTariff struct {
	Fee      bool     `json:"fee"`
	BPS      int64    `json:"fee_bps"`
	Fixed    int64    `json:"fixed_cents"`
	Currency string   `json:"currency"`
	Rate     string   `json:"rate"`
	Scenes   []string `json:"scenes"`
	Recovery bool     `json:"recovery"`
}
type paymentPrice struct {
	Cents      int64  `json:"cents"`
	Fee        int64  `json:"fee_cents"`
	Total      int64  `json:"total_cents"`
	Currency   string `json:"currency"`
	Minor      int64  `json:"minor"`
	Precision  int    `json:"precision"`
	Rate       string `json:"rate"`
	Rounding   string `json:"rounding"`
	FeeEnabled bool   `json:"fee_enabled"`
	BPS        int64  `json:"fee_bps"`
	Fixed      int64  `json:"fixed_cents"`
	Scene      string `json:"scene"`
}

var paymentRate = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})(\.[0-9]{1,8})?$`)

func channelScenes(kind string) []string {
	switch kind {
	case "wechat":
		return []string{"native", "h5"}
	case "alipay":
		return []string{"page", "wap", "qr"}
	case "epay":
		return []string{"redirect", "api"}
	default:
		return []string{"hosted"}
	}
}
func queryableChannel(kind string) bool {
	return kind == "stripe" || (payments.Gateway{Kind: kind}).USDTNetwork() != "" || kind == "paypal" || kind == "epay" || kind == "alipay" || kind == "wechat"
}

func (r *paymentTariff) validate(kind string) error {
	if r.Fixed < 0 || r.Fixed > 100_000_000 || r.BPS < 0 || r.BPS > 10_000 || r.Recovery && !queryableChannel(kind) {
		return problem(422, "手续费范围或查单方式无效")
	}
	if r.Currency == "" {
		r.Currency = "CNY"
	}
	if _, ok := payments.Scale(kind, r.Currency); !ok {
		return problem(422, "该收款通道不支持所选币种")
	}
	if r.Rate == "" && r.Currency == "CNY" {
		r.Rate = "1"
	}
	if !paymentRate.MatchString(r.Rate) {
		return problem(422, "请填写每单位收款币种对应的人民币金额，最多 8 位小数")
	}
	rate, ok := new(big.Rat).SetString(r.Rate)
	if !ok || rate.Sign() <= 0 || r.Currency == "CNY" && rate.Cmp(big.NewRat(1, 1)) != 0 {
		return problem(422, "汇率须大于零，人民币汇率必须为 1")
	}
	available := channelScenes(kind)
	if len(r.Scenes) == 0 {
		r.Scenes = []string{available[0]}
	}
	for i, scene := range r.Scenes {
		if !slices.Contains(available, scene) || slices.Contains(r.Scenes[:i], scene) {
			return problem(422, "支付场景无效或重复")
		}
	}
	return nil
}

func (r paymentTariff) quote(kind, scene string, cents int64) (paymentPrice, error) {
	var q paymentPrice
	if e := r.validate(kind); e != nil {
		return q, e
	}
	if scene == "" {
		scene = r.Scenes[0]
	}
	if !slices.Contains(r.Scenes, scene) || cents < 1 || cents > 100_000_000 {
		return q, problem(422, "支付场景尚未启用或金额超出范围")
	}
	scale, _ := payments.Scale(kind, r.Currency)
	q = paymentPrice{Cents: cents, FeeEnabled: r.Fee, BPS: r.BPS, Fixed: r.Fixed, Precision: scale, Currency: r.Currency, Rate: r.Rate, Scene: scene, Rounding: "half_up"}
	if r.Fee {
		q.Fee = (cents*r.BPS+5000)/10000 + r.Fixed
	}
	q.Total = q.Cents + q.Fee
	multiplier := int64(100)
	if scale == 0 {
		multiplier = 1
	}
	rate, _ := new(big.Rat).SetString(r.Rate)
	value := new(big.Rat).Quo(big.NewRat(q.Total*multiplier, 100), rate)
	value.Add(value, big.NewRat(1, 2))
	rounded := new(big.Int).Quo(value.Num(), value.Denom())
	if !rounded.IsInt64() || rounded.Sign() <= 0 || rounded.Int64() > 100_000_000 || kind == "stripe" && rounded.Int64() > 99_999_999 {
		return q, problem(422, "折算后的实付金额超出通道支持范围")
	}
	q.Minor = rounded.Int64()
	return q, nil
}

// Access to the previous merchant never implicitly follows a later change of
// channel credentials. Order records pin only the non-secret identity.
type paymentDetail struct {
	CloseAt                                 *int64           `json:",omitempty"`
	Product                                 string           `json:",omitempty"`
	QuoteReference                          string           `json:",omitempty"`
	Minutes                                 int              `json:",omitempty"`
	Affiliate                               *commissionTerms `json:",omitempty"`
	ManualApproval                          string
	Digest, Merchant, PlatformTrade, USDT   string
	Price                                   paymentPrice
	Recovery                                bool
	Business                                *onlinePurchase
	Delivery, Failure                       string
	Archived                                bool
	Expires, Next, LastProbe, CheckingUntil int64
	Checks                                  int
	ProbeState                              string
	Revision                                int64
}
type onlinePurchase struct {
	Plan                       commercePlan
	Order, Version, CouponHash string
	Term                       commerceTerm
	DiscountBPS                int64
	Renewal                    bool
	Attempt                    int
}
type paymentRuntime struct {
	mu           sync.Mutex
	server       *paymentServer
	checking     map[string]bool
	expiryCursor int64
}

func payDetailKey(id string) string { return "payment/detail/" + id }
func paymentFingerprint(v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		return ""
	}
	return identity.Hash(string(b))
}
func loadPaymentDetail(db persist.DB, id string, cents int64) (paymentDetail, error) {
	var d paymentDetail
	e := persist.Load(db, payDetailKey(id), &d)
	if errors.Is(e, sql.ErrNoRows) {
		d.Price = paymentPrice{Cents: cents, Total: cents, Currency: "CNY", Precision: 2, Rate: "1", Minor: cents, Rounding: "half_up"}
		return d, nil
	}
	if e == nil && (d.Price.Cents != cents || d.Price.Minor < 1 || d.Price.Currency == "" || d.Price.Precision < 0 || d.Price.Precision > 2) {
		return d, problem(409, "订单的收款快照与本地金额不一致")
	}
	return d, e
}
func savePaymentDetail(tx *sql.Tx, id string, d *paymentDetail) error {
	d.Revision++
	return persist.Save(tx, payDetailKey(id), d)
}

func receiptAmount(d paymentDetail) (string, *big.Rat, int, error) {
	if d.USDT != "" {
		amount, ok := new(big.Rat).SetString(d.USDT)
		_, part, _ := strings.Cut(d.USDT, ".")
		if !ok || amount.Sign() <= 0 || len(part) > 18 {
			return "", nil, 0, errors.New("收款数量无效")
		}
		return "USDT", amount, len(part), nil
	}
	scale := int64(100)
	if d.Price.Precision == 0 {
		scale = 1
	}
	return d.Price.Currency, big.NewRat(d.Price.Minor, scale), d.Price.Precision, nil
}

// Count the verified receipt once, including fees. An internal debit, transfer,
// deployment retry or accounting entry never creates another cash receipt.
// Legacy rows lacking a monetary snapshot have only their verified CNY value.
func commerceReceiptAmounts(tx *sql.Tx, start, end int64) (map[string]string, error) {
	rows, err := tx.Query("SELECT id,cents FROM pay_orders WHERE live=1 AND state='paid' AND settled>=? AND settled<? ORDER BY rowid", start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type entry struct {
		id    string
		value int64
	}
	var paid []entry
	for rows.Next() {
		var e entry
		if err = rows.Scan(&e.id, &e.value); err != nil {
			return nil, err
		}
		paid = append(paid, e)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sums := map[string]*big.Rat{}
	scale := map[string]int{}
	for _, row := range paid {
		d, err := loadPaymentDetail(tx, row.id, row.value)
		if err != nil {
			return nil, err
		}
		currency, amount, digits, err := receiptAmount(d)
		if err != nil {
			return nil, err
		}
		if sums[currency] == nil {
			sums[currency] = new(big.Rat)
		}
		sums[currency].Add(sums[currency], amount)
		scale[currency] = max(scale[currency], digits)
	}
	result := map[string]string{}
	for currency, amount := range sums {
		result[currency] = amount.FloatString(scale[currency])
	}
	return result, nil
}
