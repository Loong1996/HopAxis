package driver

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// This local journal records *spend authority*. The billing outbox only
// receives successful payload writes. A crash cannot create a second grant.
const sharedTable = "CREATE TABLE IF NOT EXISTS shared_wallet(id TEXT PRIMARY KEY,body BLOB NOT NULL,retained INTEGER NOT NULL)"
const saveShared = "INSERT INTO shared_wallet(id,body,retained) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body,retained=excluded.retained"

var sharedID = regexp.MustCompile(`^[a-f0-9]{24}$`)
var errSharedJournal = errors.New("共享额度日志异常，请核对节点存储")

type walletRecord struct {
	spec.SharedLease
	Used, High [2]uint64
	Gap        bool
}
type sharedWallet struct {
	mu                     sync.Mutex
	db                     *sql.DB
	rec                    walletRecord
	q                      spec.SharedQuota
	pending                [2]uint64
	demand                 [2]time.Time
	dirty, blocked, active bool
}

func (m *Manager) restoreWallets() error {
	m.wallets = map[string]*sharedWallet{}
	if m.limitDB == nil {
		return nil
	}
	if _, err := m.limitDB.Exec(sharedTable); err != nil {
		return err
	}
	rows, err := m.limitDB.Query("SELECT id,body FROM shared_wallet WHERE retained=1")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return err
		}
		v := &sharedWallet{db: m.limitDB}
		if err := v.load(id, data); err != nil {
			return err
		}
		m.wallets[id] = v
	}
	return rows.Err()
}
func (w *sharedWallet) load(id string, data []byte) error {
	if !sharedID.MatchString(id) || json.Unmarshal(data, &w.rec) != nil || w.rec.ID != id || len(w.rec.Session) < 20 || w.rec.Release {
		return errSharedJournal
	}
	for i, v := range w.rec.High {
		if v > w.rec.Cap[i] || v < w.rec.Used[i] {
			return errSharedJournal
		}
		if w.rec.Used[i] != v {
			w.rec.Gap = true
			w.rec.Used[i] = v // conservative access bound only, never exported as billed usage
			w.dirty = true
		}
	}
	return nil
}
func (w *sharedWallet) save(retain bool) error {
	raw, e := json.Marshal(w.rec)
	if e == nil {
		_, e = w.db.Exec(saveShared, w.rec.ID, raw, retain)
	}
	w.blocked = e != nil
	w.dirty = w.blocked
	if e != nil {
		return fmt.Errorf("%w: %w", errSharedJournal, e)
	}
	return nil
}
func (w *sharedWallet) checkpoint() error {
	if !w.dirty && !w.blocked && w.rec.High == w.rec.Used {
		return nil
	}
	for i := range w.pending {
		w.rec.High[i] = w.rec.Used[i] + w.pending[i]
	}
	return w.save(true)
}
func (m *Manager) walletFor(b spec.SharedBinding) (*sharedWallet, error) {
	if m.limitDB == nil || !sharedID.MatchString(b.ID) || b.Policy.Validate(false) != nil || b.Policy.Raw() == 0 {
		return nil, errSharedJournal
	}
	if w := m.wallets[b.ID]; w != nil {
		return w, nil
	}
	var data []byte
	w := &sharedWallet{db: m.limitDB, q: b.Policy}
	err := m.limitDB.QueryRow("SELECT body FROM shared_wallet WHERE id=?", b.ID).Scan(&data)
	if err == nil {
		if err = w.load(b.ID, data); err != nil {
			return nil, err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		w.rec = walletRecord{SharedLease: spec.SharedLease{ID: b.ID, Session: rand.Text(), Window: b.Policy.Window(time.Now())}}
	} else {
		return nil, err
	}
	if err = w.save(true); err != nil {
		return nil, err
	}
	m.wallets[b.ID] = w
	return w, nil
}

// Called after all old workers have drained and before the new map is exposed.
func (m *Manager) activateWallets(next map[string]*config) {
	if len(m.wallets) == 0 {
		return
	}
	active := map[string]spec.SharedQuota{}
	for _, c := range next {
		for _, b := range c.Shared {
			active[b.ID] = b.Policy
		}
	}
	for id, w := range m.wallets {
		w.mu.Lock()
		q, ok := active[id]
		if ok {
			w.q = q
		}
		w.active = ok
		w.mu.Unlock()
	}
}
func (w *sharedWallet) roll(now time.Time) bool {
	if !w.active {
		return true
	}
	period := w.q.Window(now)
	if w.rec.Window == period {
		return true
	}
	if period < w.rec.Window || w.pending != [2]uint64{} {
		return false
	}
	if w.q.Bonus != nil && w.rec.Window >= w.q.Cycle(now) {
		// Expiration within a billing cycle revokes unused credit locally. Keep
		// the acknowledged serial and actual spend. The controller will reissue
		// a safe limit only after this high-water mark has been persisted.
		w.rec.Window = period
		w.rec.Cap = w.rec.Used
		w.rec.High = w.rec.Used
	} else {
		w.rec = walletRecord{SharedLease: spec.SharedLease{ID: w.rec.ID, Session: rand.Text(), Window: period}}
	}
	w.demand = [2]time.Time{}
	return w.save(true) == nil
}
func (w *sharedWallet) reason(now time.Time, request bool) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.active || w.blocked {
		return "storage"
	}
	if w.q.Expired(now) {
		return "expired"
	}
	if !w.roll(now) {
		return "shared"
	}
	for i, limit := range w.q.Budget() {
		if limit == 0 {
			continue
		}
		if w.rec.Cap[i] <= w.rec.Used[i] {
			if request {
				w.demand[i] = now
			}
			if w.rec.Cap[i] == limit {
				return "quota"
			}
			return "shared"
		}
	}
	return ""
}

type walletReservation struct {
	w       *sharedWallet
	lane, n int
}

func (w *sharedWallet) reserve(now time.Time, down, packet bool, n int) (int, walletReservation) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.active || w.blocked || w.q.Expired(now) || !w.roll(now) {
		return 0, walletReservation{}
	}
	i := w.q.Lane(down)
	if i < 0 {
		if w.rec.Cap[0] <= w.rec.Used[0] {
			return 0, walletReservation{}
		}
		return n, walletReservation{}
	}
	w.demand[i] = now
	v := w.rec.Used[i] + w.pending[i]
	cap := min(w.rec.Cap[i], w.q.Raw())
	if v >= cap || packet && uint64(n) > cap-v {
		return 0, walletReservation{}
	}
	size := int(min(uint64(n), cap-v))
	end := v + uint64(size)
	if end > w.rec.High[i] {
		// At most 64 KiB of unspent credit can be stranded by an abrupt power loss.
		w.rec.High[i] = min(cap, end+min(uint64(65536), cap/1024))
		if w.save(true) != nil {
			return 0, walletReservation{}
		}
	}
	w.pending[i] += uint64(size)
	return size, walletReservation{w, i, size}
}
func (r walletReservation) finish(actual int) {
	if r.w == nil {
		return
	}
	w := r.w
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending[r.lane] -= uint64(r.n)
	w.rec.Used[r.lane] += uint64(min(r.n, actual))
	w.dirty = true
}

// Independent entry, logical rule and entitlement accounting all authorize
// the same write. Return every unused byte on a short or failed write.
type quotaReservation struct {
	local *guard
	n     int
	epoch int64
	down  bool
	pools [spec.MaxSharedBindings]walletReservation
}

func (g *guard) authorize(now time.Time, down, packet bool, n int) (int, quotaReservation) {
	if g == nil {
		return n, quotaReservation{}
	}
	allowed, epoch := g.grant(now, down, packet, n)
	r := quotaReservation{local: g, n: allowed, epoch: epoch, down: down}
	for i, w := range g.wallets {
		if allowed == 0 {
			break
		}
		allowed, r.pools[i] = w.reserve(now, down, packet, allowed)
	}
	return allowed, r
}
func (r quotaReservation) finish(written int) {
	if r.local == nil {
		return
	}
	r.local.refund(r.epoch, r.down, r.n-written)
	for _, p := range r.pools {
		p.finish(written)
	}
}
func (m *Manager) SharedActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.wallets) > 0
}
func (m *Manager) SharedUsage(now time.Time) []spec.SharedSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	var samples []spec.SharedSample
	for _, id := range slices.Sorted(maps.Keys(m.wallets)) {
		w := m.wallets[id]
		w.mu.Lock()
		if !w.roll(now) || w.checkpoint() != nil {
			w.mu.Unlock()
			continue
		}
		if !w.active && w.pending == [2]uint64{} && w.rec.Cap != w.rec.Used {
			w.rec.Cap = w.rec.Used
			if w.save(true) != nil {
				w.mu.Unlock()
				continue
			}
		}
		sample := spec.SharedSample{SharedLease: w.rec.SharedLease, Used: w.rec.Used, Gap: w.rec.Gap, Closed: !w.active}
		for i, t := range w.demand {
			sample.Demand[i] = now.Sub(t) < 15*time.Second
		}
		w.mu.Unlock()
		samples = append(samples, sample)
	}
	return samples
}
func (m *Manager) SetSharedLeases(leases []spec.SharedLease, now time.Time) error {
	return m.SetNegotiatedLeases(leases, now, false)
}

// A downgraded peer might treat a credit pool's wire maximum as an
// ordinary traffic allowance. Never install its response for that pool.
func (m *Manager) SetNegotiatedLeases(leases []spec.SharedLease, now time.Time, credit bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range leases {
		w := m.wallets[v.ID]
		if w == nil {
			continue
		}
		w.mu.Lock()
		if w.q.MeterCredit() && !credit {
			w.mu.Unlock()
			continue
		}
		if v.Session != w.rec.Session || v.Window != w.rec.Window || v.Serial < w.rec.Serial {
			w.mu.Unlock()
			continue
		}
		if (!w.active && !v.Release || w.active && v.Release) && v.Serial > w.rec.Serial {
			// Reconcile an old allocation that crossed an assignment change.
			// Confirm its serial without spending any of the returned credit.
			w.rec.Serial = v.Serial
			w.rec.Cap = w.rec.Used
			w.rec.High = w.rec.Used
			for i := range w.pending {
				w.rec.Cap[i] += w.pending[i]
				w.rec.High[i] = w.rec.Cap[i]
			}
			err := w.save(true)
			w.mu.Unlock()
			if err != nil {
				return err
			}
			continue
		}
		if v.Release {
			if !w.active && w.rec.Cap == w.rec.Used && v.Cap == w.rec.Used {
				w.rec.Serial = v.Serial
				err := w.save(false)
				w.mu.Unlock()
				if err != nil {
					return err
				}
				delete(m.wallets, v.ID)
			} else {
				w.mu.Unlock()
			}
			continue
		}
		if w.active && v.Serial > w.rec.Serial && w.q.Window(now) == v.Window {
			budget := w.q.Budget()
			if v.Cap[0] > budget[0] || v.Cap[1] > budget[1] {
				w.mu.Unlock()
				return errors.New("共享额度超过已授权的本期上限")
			}
			w.rec.SharedLease = v
			for i, used := range w.rec.Used {
				w.rec.High[i] = used + w.pending[i]
				w.rec.Cap[i] = max(v.Cap[i], w.rec.High[i])
			}
			if err := w.save(true); err != nil {
				w.mu.Unlock()
				return err
			}
		}
		w.mu.Unlock()
	}
	return nil
}
