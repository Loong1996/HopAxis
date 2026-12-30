package driver

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// UTC boundaries avoid different cycles on machines in different zones.
func period(l *spec.ServiceLimits, now time.Time) (start, end time.Time) {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch l.Reset {
	case "daily":
		return day, day.AddDate(0, 0, 1)
	case "weekly":
		start = day.AddDate(0, 0, -(int(now.Weekday())+6)%7)
		return start, start.AddDate(0, 0, 7)
	case "monthly":
		month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		boundary := func(m time.Time) time.Time {
			maxDay := m.AddDate(0, 1, -1).Day()
			return m.AddDate(0, 0, min(maxDay, max(1, l.ResetDay))-1)
		}
		if now.Before(boundary(month)) {
			month = month.AddDate(0, -1, 0)
		}
		return boundary(month), boundary(month.AddDate(0, 1, 0))
	}
	return
}

const (
	quotaTable = `CREATE TABLE IF NOT EXISTS listener_quota(id TEXT PRIMARY KEY,at INTEGER NOT NULL,up INTEGER NOT NULL,down INTEGER NOT NULL)`
	saveQuota  = `INSERT INTO listener_quota(id,at,up,down) VALUES(?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET at=excluded.at,up=excluded.up,down=excluded.down`
)

type totals struct{ up, down uint64 }

func (t totals) amount(direction string) uint64 {
	switch direction {
	case "upload":
		return t.up
	case "download":
		return t.down
	case "max":
		return max(t.up, t.down)
	default:
		return t.up + t.down
	}
}

// The ledger survives listener replacement and never follows a port number.
// Reserve bytes in SQLite before sending. A hard crash may charge the unused
// part of an outstanding reservation, never grant extra bytes. Reconcile idle
// reservations on each checkpoint and clean shutdown.
type ledger struct {
	bonus            *spec.BonusBalance
	bonusGuard       *guard
	nextBonus        int64
	bonusDirty       bool
	mu               sync.Mutex
	id               string
	db               *sql.DB
	at               int64
	actual, reserved totals
	fault            error
	dirty            bool
}

func (m *Manager) ledgerFor(l *config) (*ledger, error) {
	id := l.ID + "/" + l.ServiceID
	if book := m.ledgers[id]; book != nil {
		return book, nil
	}
	if m.limitDB == nil {
		return nil, errors.New("quota policy requires durable Node storage")
	}
	if !m.quotaReady {
		if _, e := m.limitDB.Exec(quotaTable); e != nil {
			return nil, e
		}
		m.quotaReady = true
	}
	b := &ledger{db: m.limitDB, id: id}
	e := m.limitDB.QueryRow("SELECT at,up,down FROM listener_quota WHERE id=?", id).Scan(&b.at, &b.actual.up, &b.actual.down)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	b.reserved = b.actual
	m.ledgers[id] = b
	return b, nil
}
func (b *ledger) checkpoint() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.dirty && b.fault == nil {
		return nil
	}
	return b.write(b.actual)
}
func (b *ledger) write(r totals) error {
	if e := b.persistQuota(r); e != nil {
		b.fault = fmt.Errorf("额度存储失败 %w", e)
		return b.fault
	}
	b.reserved = r
	b.fault = nil
	b.dirty = r != b.actual
	return nil
}

// A guard belongs to one entry only. Shared transit workers never receive it.
type guard struct {
	wallets []*sharedWallet
	cfg     spec.ServiceLimits
	expires time.Time
	book    *ledger
	maxRaw  uint64
	weight  uint64
	active  *admissions
}

func (m *Manager) guardFor(c *config) (*guard, error) {
	if c.Limits == nil && len(c.Shared) == 0 {
		return nil, nil
	}
	g := &guard{}
	if c.Limits != nil {
		g.cfg = *c.Limits
	}
	g.active = newAdmissions(g.cfg.MaxConnections, g.cfg.MaxIPs)
	for _, b := range c.Shared {
		w, err := m.walletFor(b)
		if err != nil {
			return nil, err
		}
		g.wallets = append(g.wallets, w)
	}
	if g.cfg.ExpiresAt != "" {
		g.expires, _ = time.Parse(time.RFC3339, g.cfg.ExpiresAt)
	}
	if g.cfg.QuotaBytes > 0 {
		b, err := m.ledgerFor(c)
		if err != nil {
			return nil, err
		}
		g.book = b
		g.weight = uint64(g.cfg.MultiplierMilli)
		if g.weight == 0 {
			g.weight = 1000
		}
		g.maxRaw = g.cfg.QuotaBytes * 1000 / g.weight
	}
	return g, nil
}

func (g *guard) expired(now time.Time) bool { return !g.expires.IsZero() && !now.Before(g.expires) }

// The first access after a cycle boundary creates a new accounting epoch.
// Changing a policy mid-cycle retains existing consumption.
func (g *guard) roll(now time.Time) time.Time {
	b := g.book
	start, end := period(&g.cfg, now)
	if g.cfg.Bonus != nil {
		if e := g.syncBonus(now, start); e != nil {
			b.fault = e
			return end
		}
	} else {
		b.bonusGuard = nil
	}
	if !start.IsZero() && b.at < start.Unix() {
		b.at = start.Unix()
		b.actual, b.reserved = totals{}, totals{}
		b.dirty = true
	} else if b.at == 0 {
		b.at = now.Unix()
	}
	if b.bonusDirty {
		if err := b.write(b.actual); err != nil {
			b.fault = err
		}
	}
	return end
}

func (g *guard) state(now time.Time) spec.LimitUsage { return g.usage(now, false) }
func (g *guard) usage(now time.Time, withBonus bool) spec.LimitUsage {
	var result spec.LimitUsage
	if g.book != nil {
		b := g.book
		b.mu.Lock()
		until := g.roll(now)
		if !until.IsZero() {
			result.NextReset = until.Format(time.RFC3339)
		}
		raw := b.actual.amount(g.cfg.Direction)
		if withBonus && g.cfg.Bonus != nil && b.bonus != nil {
			result.Bonus = b.bonus.Report(now, raw)
		}
		if raw >= g.maxRaw {
			result.UsedBytes = g.cfg.QuotaBytes
			if g.cfg.Bonus != nil {
				result.UsedBytes = g.maxRaw * g.weight / 1000
			}
			result.Paused = "quota"
		} else {
			result.UsedBytes = raw * g.weight / 1000
		}
		if b.fault != nil {
			result.Paused = "storage"
		}
		b.mu.Unlock()
	}
	for _, w := range g.wallets {
		if reason := w.reason(now, false); reason != "" && result.Paused == "" {
			result.Paused = reason
		}
	}
	if g.expired(now) {
		result.Paused = "expired"
	}
	result.Connections, result.IPs = g.active.counts()
	return result
}

// Enforce the quota atomically across TCP and UDP and all simultaneous peers.
// Stream writes may consume a partial final budget. Datagrams are indivisible.
func (g *guard) grant(now time.Time, down, packet bool, n int) (int, int64) {
	if g == nil {
		return n, 0
	}
	if g.expired(now) {
		return 0, 0
	}
	b := g.book
	if b == nil {
		return n, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	g.roll(now)
	if b.fault != nil {
		return 0, 0
	}
	used := b.actual.amount(g.cfg.Direction)
	if used >= g.maxRaw {
		return 0, 0
	}
	if (g.cfg.Direction == "upload" && down) || (g.cfg.Direction == "download" && !down) {
		return n, 0
	}
	value, reserved := &b.actual.up, b.reserved.up
	if down {
		value, reserved = &b.actual.down, b.reserved.down
	}
	if g.cfg.Direction == "max" {
		used = *value
	}
	left := g.maxRaw - used
	if uint64(n) > left {
		if packet {
			return 0, 0
		}
		n = int(left)
	}
	if *value+uint64(n) > reserved {
		// At most 512 KiB per direction, or 1/1024th of a small budget.
		reserve := min(left, max(uint64(n), min(uint64(512<<10), g.maxRaw/1024)))
		r := b.reserved
		if down {
			r.down = *value + reserve
		} else {
			r.up = *value + reserve
		}
		if e := b.write(r); e != nil {
			return 0, 0
		}
	}
	*value += uint64(n)
	b.dirty = true
	return n, b.at
}

// An unsuccessful write refunds bytes only within the same accounting epoch.
func (g *guard) refund(epoch int64, down bool, n int) {
	if epoch == 0 || n <= 0 {
		return
	}
	g.book.mu.Lock()
	defer g.book.mu.Unlock()
	if g.book.at == epoch {
		v := &g.book.actual.up
		if down {
			v = &g.book.actual.down
		}
		*v -= min(*v, uint64(n))
		g.book.dirty = true
	}
}
