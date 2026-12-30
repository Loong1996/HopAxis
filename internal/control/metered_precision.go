package control

import (
	"database/sql"
	"errors"
	"math/big"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func (r meteredRate) valid() bool {
	if r.Multiplier < 1 || r.Multiplier > 100000 {
		return false
	}
	if r.PriceMilli == 0 {
		return r.Price >= 1 && r.Price <= 1000000 && r.Unit == ""
	}
	return r.Price == 0 && r.PriceMilli >= 1 && r.PriceMilli <= 1000000000 && (r.Unit == "" || r.Unit == "GiB" || r.Unit == "GB")
}

func (r meteredRate) denominator() int64 {
	if r.Unit == "GB" {
		return 1_000_000_000 * 1_000_000
	}
	return 1 << 30 * 1_000_000
}

func (r meteredRate) amount(rx, tx uint64, carry int64) (int64, int64, bool) {
	return r.scaledAmount(rx, tx, carry, false)
}
func (r meteredRate) scaledAmount(rx, tx uint64, carry int64, double bool) (int64, int64, bool) {
	if !r.valid() || carry < 0 || carry >= r.denominator() {
		return 0, 0, false
	}
	n := new(big.Int).SetUint64(rx)
	n.Add(n, new(big.Int).SetUint64(tx))
	n.Mul(n, big.NewInt(r.Price*1000+r.PriceMilli))
	n.Mul(n, big.NewInt(r.Multiplier))
	if double {
		n.Lsh(n, 1)
	}
	n.Add(n, big.NewInt(carry))
	rem := new(big.Int)
	n.QuoRem(n, big.NewInt(r.denominator()), rem)
	return n.Int64(), rem.Int64(), n.IsInt64() && n.Sign() >= 0 && n.Int64() <= commerceMaxCents
}

// Only opt-in milli-fen tariffs carry sub-fen amounts across UTC days.
// Subtract the prior trusted counter before applying the price. A late
// report can add to that day but can never move a previous day's debit.
func (r meteredRate) nextCost(prev, s meteredOrder, direction string, carry int64) (int64, int64, bool) {
	if s.Gap || prev.Gap || s.RX < prev.RX || s.TX < prev.TX || s.Reported < prev.Reported {
		return 0, carry, false
	}
	rx, tx := s.RX, s.TX
	if r.PriceMilli > 0 {
		rx -= prev.RX
		tx -= prev.TX
	}
	switch direction {
	case "upload":
		tx = 0
	case "download":
		rx = 0
	case "max":
		rx, tx = max(s.RX, s.TX), 0
		if r.PriceMilli > 0 {
			rx -= max(prev.RX, prev.TX)
		}
	}
	n, remainder, ok := r.scaledAmount(rx, tx, carry, direction == "total2")
	if r.PriceMilli == 0 {
		return n, 0, ok
	}
	if !ok || prev.Cost < 0 || prev.Cost > commerceMaxCents-n {
		return 0, carry, false
	}
	return n + prev.Cost, remainder, true
}

// Express the uncharged remainder exactly, also for fractions below
// one milli-fen. Both numbers fit within a browser's safe integer range.
func showMeteredCarry(db persist.DB, id string, r meteredRate, row map[string]any) error {
	if r.PriceMilli == 0 {
		return nil
	}
	n, e := meteredCarry(db, id)
	if e != nil {
		return e
	}
	row["carry_numerator"] = n
	row["carry_denominator"] = r.denominator()
	return nil
}

func meteredCarry(db persist.DB, id string) (int64, error) {
	var n int64
	e := persist.Load(db, "metered-carry/"+id, &n)
	if errors.Is(e, sql.ErrNoRows) {
		return 0, nil
	}
	return n, e
}
