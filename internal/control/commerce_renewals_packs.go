package control

import (
	"database/sql"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Freeze the agreed units even if the administrator later replaces the tiers.
type renewalGrant struct {
	Note      string           `json:"note,omitempty"`
	Bonus     *spec.BonusGrant `json:"bonus,omitempty"`
	Validity  string           `json:"validity,omitempty"`
	UnitBytes uint64           `json:"unit_bytes"`
	UnitPrice int64            `json:"unit_price"`
	Quantity  int              `json:"quantity"`
}

func renewalOrderTx(tx *sql.Tx, user string, cmd renewalCommand) (any, error) {
	p := commercePurchase{Plan: cmd.Plan, Key: cmd.Key, Version: cmd.SubscriptionVersion}
	if cmd.Action == "pack" {
		cmd.renewalQuote.subscriptionVersion = cmd.SubscriptionVersion
	}
	v, err := commerceOrderTx(tx, user, p, cmd.Action, cmd.renewalQuote, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	order := v.(commerceOrder)
	var grant renewalGrant
	if err = persist.Load(tx, "commerce-grant/"+order.ID, &grant); errors.Is(err, sql.ErrNoRows) {
		return order, nil // pre-upgrade idempotent replay
	} else if err != nil {
		return nil, err
	}
	return struct {
		commerceOrder
		Grant renewalGrant `json:"grant"`
	}{order, grant}, nil
}

func (r renewalRule) tiers() []renewalPack {
	if len(r.Packs) > 0 {
		return r.Packs
	}
	if r.PackBytes == 0 && r.PackPrice == 0 {
		return nil
	}
	return []renewalPack{{Bytes: r.PackBytes, Price: r.PackPrice}}
}

func (r *renewalRule) validatePacks(base uint64) error {
	if len(r.Packs) > 20 || r.PackMaxQuantity < 0 || r.PackMaxQuantity > maxPackQuantity {
		return problem(422, "最多设置 20 档流量包，每单最多购买 100 份")
	}
	if len(r.Packs) > 0 {
		first := r.Packs[0]
		if (r.PackBytes != 0 || r.PackPrice != 0) && (first.Bytes != r.PackBytes || first.Price != r.PackPrice) {
			return problem(422, "默认流量包须与第一档一致")
		}
		r.PackBytes, r.PackPrice = first.Bytes, first.Price
	}
	seen := map[uint64]bool{}
	for _, pack := range r.tiers() {
		if base == 0 || base >= maxPackQuota || pack.Bytes == 0 || pack.Bytes > maxPackQuota-base || pack.Price <= 0 || pack.Price > commerceMaxCents || seen[pack.Bytes] {
			return problem(422, "请为定额套餐设置不重复的流量包大小和有效价格，或清空全部档位停售")
		}
		seen[pack.Bytes] = true
	}
	return nil
}

// Bound by remaining headroom and the maximum single debit before multiplying.
func (r renewalRule) packLimit(pack renewalPack, quota uint64) int {
	if quota >= maxPackQuota || pack.Bytes == 0 || pack.Price <= 0 {
		return 0
	}
	n := min(max(1, r.PackMaxQuantity), maxPackQuantity)
	return int(min(uint64(n), (maxPackQuota-quota)/pack.Bytes, uint64(commerceMaxCents/pack.Price)))
}

func (r renewalRule) quotePack(q renewalQuote) (renewalGrant, error) {
	if r.Version == "" || r.Version != q.Version || r.PackBytes == 0 {
		return renewalGrant{}, problem(409, "流量包已停售或价格、规格有变，请刷新")
	}
	bytes, qty := r.PackBytes, 1
	if q.PackBytes != nil || q.Quantity != nil {
		if q.PackBytes == nil || q.Quantity == nil || q.subscriptionVersion == "" {
			return renewalGrant{}, problem(422, "请选择流量包档位、份数并提交订阅版本")
		}
		bytes, qty = *q.PackBytes, *q.Quantity
	}
	for _, pack := range r.tiers() {
		if pack.Bytes != bytes {
			continue
		}
		if qty < 1 || qty > r.packLimit(pack, 0) {
			return renewalGrant{}, problem(422, "流量包数量、金额或总额度超出上限")
		}
		return renewalGrant{UnitBytes: bytes, UnitPrice: pack.Price, Quantity: qty}, nil
	}
	return renewalGrant{}, problem(422, "该套餐不提供此流量包档位")
}
