package driver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const bonusTable = `CREATE TABLE IF NOT EXISTS listener_bonus(id TEXT PRIMARY KEY, state BLOB NOT NULL)`
const saveBonus = `INSERT INTO listener_bonus(id,state) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state`

// The existing quota row is the high-water mark for the open segment.
// Only a grant change, expiry or reset needs an additional journal write.
// The two snapshots must commit together before spending in a new segment.
func (b *ledger) persistQuota(r totals) error {
	if !b.bonusDirty {
		_, e := b.db.Exec(saveQuota, b.id, b.at, r.up, r.down)
		return e
	}
	payload, e := json.Marshal(b.bonus)
	if e != nil {
		return e
	}
	tx, e := b.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(saveQuota, b.id, b.at, r.up, r.down); e != nil {
		return e
	}
	if _, e = tx.Exec(saveBonus, b.id, payload); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	b.bonusDirty = false
	return nil
}
func (b *ledger) loadBonus() error {
	if b.bonus != nil {
		return nil
	}
	if _, e := b.db.Exec(bonusTable); e != nil {
		return e
	}
	var data []byte
	err := b.db.QueryRow("SELECT state FROM listener_bonus WHERE id=?", b.id).Scan(&data)
	var book spec.BonusBalance
	if err == nil {
		if e := json.Unmarshal(data, &book); e != nil || book.Weight == 0 || book.Weight > 1_000_000 || len(book.Pools) > spec.MaxBonusGrants {
			return errors.New("赠量账目无效")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	b.bonus = &book
	return nil
}
func (g *guard) syncBonus(now time.Time, start time.Time) error {
	b := g.book
	cycle := int64(0)
	if !start.IsZero() {
		cycle = start.Unix()
	}
	unix := now.Unix()
	if b.bonusGuard == g && b.bonus != nil && b.bonus.Cycle == cycle && unix >= b.bonus.Segment && (b.nextBonus == 0 || unix < b.nextBonus) {
		return nil
	}
	if e := b.loadBonus(); e != nil {
		return e
	}
	balance := *b.bonus
	balance.Pools = slices.Clone(balance.Pools)
	used := b.actual.amount(g.cfg.Direction)
	if balance.Weight == 0 && cycle > 0 && b.at < cycle {
		used = 0
	}
	if e := balance.Advance(g.cfg.Bonus, g.cfg.QuotaBytes*1000/g.weight, g.cfg.MultiplierMilli, cycle, now, used, used); e != nil {
		return e
	}
	g.maxRaw = balance.Ceiling()
	b.bonus, b.bonusGuard = &balance, g
	b.nextBonus = g.cfg.Bonus.Next(unix)
	b.bonusDirty, b.dirty = true, true
	return nil
}
