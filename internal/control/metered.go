package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const meteredKey = "metered-v1"
const meteredUsage = "SELECT day,node,service,listener,rx,tx,incomplete FROM usage WHERE role='entry' AND day BETWEEN ? AND ? ORDER BY day"

type meteredRate struct {
	Price      int64  `json:"price,omitempty"` // legacy fen per GiB
	PriceMilli int64  `json:"price_milli,omitempty"`
	Unit       string `json:"unit,omitempty"`
	Multiplier int64  `json:"multiplier_milli"`
}

type meteredGrant struct {
	WaivedAt     int64             `json:",omitempty"`
	ReserveCents int64             `json:",omitempty"`
	Product      *spec.ProductRate `json:",omitempty"`
	Double       bool              `json:",omitempty"`
	ID           string
	Request      string
	Account      string
	Service      string
	Template     string `json:",omitempty"`
	StockVersion string `json:",omitempty"`
	Name         string
	Start        string
	End          string
	Rate         meteredRate
	Binding      string
	Entries      map[string]string         // authorized node -> fresh listener
	Ports        map[string]spec.EntryPort `json:",omitempty"`
	Job          string
	State        string
	Stop         bool
	Paused       bool
	Due          int64
}

type meteredOrder struct {
	Day      string `json:"day"`
	RX       uint64 `json:"rx"`
	TX       uint64 `json:"tx"`
	Cost     int64  `json:"cost"`
	Paid     int64  `json:"paid"`
	Gap      bool   `json:"gap"`
	Reported int    `json:"reported"`
	Ref      string `json:"ref,omitempty"`
}

func meteredLoad(db persist.DB) ([]*meteredGrant, error) {
	var list []*meteredGrant
	err := persist.Load(db, meteredKey, &list)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return list, err
}

func meteredOrders(db persist.DB, id string) (map[string]meteredOrder, error) {
	orders := map[string]meteredOrder{}
	err := persist.Load(db, "metered-orders/"+id, &orders)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return orders, err
}

// Recompute the entire day's price before subtracting the settled amount.
// Integer arithmetic keeps sampling frequency and machine word size irrelevant.
func (r meteredRate) price(rx, tx uint64) (int64, bool) {
	n, _, ok := r.amount(rx, tx, 0)
	return n, ok
}

func meteredSamples(tx *sql.Tx, grants []*meteredGrant, since, today string) (map[string]map[string]meteredOrder, error) {
	start := today
	byListener := map[string]*meteredGrant{}
	result := map[string]map[string]meteredOrder{}
	for _, g := range grants {
		if g.WaivedAt != 0 || g.State == "failed" || g.State == "opening" {
			continue
		}
		start = min(start, g.Start)
		for _, listener := range g.Entries {
			byListener[listener] = g
		}
		result[g.ID] = map[string]meteredOrder{}
	}
	if len(byListener) == 0 {
		return result, nil
	}
	rows, err := tx.Query(meteredUsage, max(start, since), today)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u spec.Usage
		if err := rows.Scan(&u.Day, &u.NodeID, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); err != nil {
			return nil, err
		}
		g := byListener[u.ListenerID]
		if g == nil || g.Service != u.ServiceID || g.Entries[u.NodeID] != u.ListenerID || u.Day < g.Start || g.End != "" && u.Day > g.End {
			continue
		}
		o := result[g.ID][u.Day]
		o.Day = u.Day
		o.Reported++
		if u.Incomplete || math.MaxUint64-o.RX < u.RX || math.MaxUint64-o.TX < u.TX {
			o.Gap = true
		} else {
			o.RX += u.RX
			o.TX += u.TX
		}
		result[g.ID][u.Day] = o
	}
	return result, rows.Err()
}

type meteredWallet struct {
	held    int64
	holds   map[string]int64
	balance int64
	enabled bool
}

func meteredBalance(tx *sql.Tx, user string) (*meteredWallet, error) {
	var w meteredWallet
	var sponsor sql.NullString
	if err := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", user).Scan(&w.enabled, &sponsor); err != nil {
		return nil, err
	}
	err := tx.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", user).Scan(&w.balance)
	if err == nil {
		w.holds, w.held, err = meterHolds(tx, user)
	}
	if err == nil && w.held > w.balance {
		return nil, problem(409, "账户余额低于按量离线预留")
	}
	return &w, err
}

// A missing snapshot never clears debt or advances a baseline. A gap freezes
// the last trusted totals, including any already incurred outstanding debt.
func (g *meteredGrant) settle(tx *sql.Tx, samples map[string]meteredOrder, wallet *meteredWallet) error {
	return g.settleDirection(tx, samples, wallet, g.billingDirection())
}
func (g *meteredGrant) billingDirection() string {
	if g.Double {
		return "total2"
	}
	return "total"
}
func (g *meteredGrant) settleDirection(tx *sql.Tx, samples map[string]meteredOrder, wallet *meteredWallet, direction string) error {
	orders, err := meteredOrders(tx, g.ID)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"upload", "download", "max", "total", "total2"}, direction) {
		return problem(409, "计量方向无效")
	}
	var carry int64
	if g.Rate.PriceMilli > 0 {
		carry, err = meteredCarry(tx, g.ID)
		if err != nil {
			return err
		}
	}
	before := carry
	changed := false
	for _, day := range slices.Sorted(maps.Keys(samples)) {
		prev, s := orders[day], samples[day]
		cost, next, ok := g.Rate.nextCost(prev, s, direction, carry)
		if !ok {
			s.Gap = true
			samples[day] = s
			prev.Day, prev.Gap, prev.Reported = day, true, max(prev.Reported, s.Reported)
		} else {
			carry = next
			prev.Day, prev.RX, prev.TX, prev.Cost, prev.Reported = day, s.RX, s.TX, cost, s.Reported
		}
		if prev != orders[day] {
			orders[day] = prev
			changed = true
		}
	}
	// Usage may arrive on a full exchange before the shared wallet
	// has been negotiated again. A bill cannot lead the proven local
	// high-water mark. Retry from the same order and carry next scan.
	if g.ReserveCents > 0 && (changed || g.Due > 0) {
		p, e := loadBudget(tx, meterPoolID(g.ID))
		if e != nil {
			return e
		}
		if !p.Policy.MeterCredit() {
			return problem(409, "预留账本缺失")
		}
		used, _ := p.totals()
		_, reported, _, e := g.credit(direction).ceiling(orders, wallet.holds[g.ID])
		if e != nil {
			return e
		}
		if reported > used[0] {
			return nil
		}
	}
	if before != carry {
		if err = persist.Save(tx, "metered-carry/"+g.ID, carry); err != nil {
			return err
		}
	}
	g.Due = 0
	days := []string{}
	for day, o := range orders {
		if o.Cost > o.Paid {
			days = append(days, day)
		}
	}
	slices.Sort(days)
	for _, day := range days {
		o := orders[day]
		delta := o.Cost - o.Paid
		if delta > wallet.available(g.ID) || g.ReserveCents > 0 && delta > wallet.holds[g.ID] || g.Due > 0 {
			g.Due += delta
			continue
		}
		if g.ReserveCents > 0 {
			if e := wallet.hold(tx, g.Account, g.ID, wallet.holds[g.ID]-delta, false); e != nil {
				return e
			}
		}
		o.Ref = fmt.Sprintf("metered/%s/%s/%d", g.ID, day, o.Cost)
		if err := commerceMove(tx, g.Account, o.Ref, "metered", "按流量 · "+g.Name+" · "+day, -delta); err != nil {
			return err
		}
		wallet.balance -= delta
		o.Paid = o.Cost
		orders[day] = o
		changed = true
	}
	if changed {
		if err := persist.Save(tx, "metered-orders/"+g.ID, orders); err != nil {
			return err
		}
	}
	return g.credit(direction).refresh(tx, wallet, orders, g.End != "", !g.Stop && g.Due == 0)
}

func (s *Server) meteredReconcile() error {
	return s.meteredScan("")
}

// A fast scan only needs to open a grant's historical orders when the
// authoritative sample changed or there is money still outstanding. Keep
// exactly two days, never balances or authorization decisions. The cache
// is local to this controller process and is published only after commit.
type meteredWindow struct {
	account, service, day string
	rate                  meteredRate
	yesterday, today      meteredOrder
}

func (s *Server) meteredScan(since string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var settled map[string]meteredWindow
	err := s.db.Update(func(tx *sql.Tx) error {
		grants, err := meteredLoad(tx)
		if err != nil || len(grants) == 0 {
			return err
		}
		now := time.Now().UTC()
		today, yesterday := now.Format(time.DateOnly), now.AddDate(0, 0, -1).Format(time.DateOnly)
		const maxCached = spec.MaxServices
		settled = make(map[string]meteredWindow, min(len(grants), maxCached))
		d, err := active(tx)
		if err != nil {
			return err
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		store, err := loadStorefront(tx)
		if err != nil {
			return err
		}
		dirty := false
		for _, g := range grants {
			if g.Job == "" || d.Job.ID == g.Job {
				continue
			}
			j, err := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", g.Job)
			if err != nil {
				return err
			}
			if g.State == "opening" && j.Status != "succeeded" {
				g.State = "failed"
				if g.ReserveCents > 0 {
					w, e := meteredBalance(tx, g.Account)
					if e != nil {
						return e
					}
					if e = g.credit(g.billingDirection()).refresh(tx, w, nil, true, false); e != nil {
						return e
					}
				}
			} else {
				if j.Status == "succeeded" {
					g.Paused = g.State == "stopping"
				}
				g.State = "active"
			}
			g.Job = ""
			dirty = true
		}
		samples, err := meteredSamples(tx, grants, since, today)
		if err != nil {
			return err
		}
		// Settle every bill against the same wallet before choosing whether
		// to restart a service. A later debit may consume the last cent.
		wallets := map[string]*meteredWallet{}
		services := map[string]spec.Service{}
		for _, g := range grants {
			if g.WaivedAt != 0 || g.State == "failed" || g.State == "opening" {
				continue
			}
			if g.End == "" {
				svc, ok := meteredService(cur.Catalog, g.Service)
				if !ok || meteredBinding(cur.Catalog, svc) != g.Binding || svc.Disabled != g.Paused {
					dirty = dirty || g.State != "review"
					g.State = "review"
					continue
				}
				// An opening deployment may have been in flight on upgrade.
				if len(g.Ports) == 0 && !svc.Disabled {
					g.Ports = meteredEntryPorts(cur.Plan, g)
					dirty = true
				}
				services[g.ID] = svc
			} else if len(samples[g.ID]) == 0 && g.Due == 0 && g.ReserveCents == 0 {
				continue
			}
			if wallets[g.Account] == nil {
				wallets[g.Account], err = meteredBalance(tx, g.Account)
				if err != nil {
					return err
				}
			}
			day := samples[g.ID]
			window := meteredWindow{g.Account, g.Service, today, g.Rate, day[yesterday], day[today]}
			// Full reconciliation always reads historical orders, including
			// late records, and clears any stale grant or debt information.
			due := g.Due
			if g.ReserveCents > 0 || since != yesterday || due != 0 || s.settledUsage[g.ID] != window {
				if err := g.settle(tx, day, wallets[g.Account]); err != nil {
					return err
				}
			}
			if g.Due == 0 && (since == yesterday || since == "") && len(settled) < maxCached {
				settled[g.ID] = window
			}
			dirty = dirty || due != g.Due
		}
		holds, err := targetMeteredHolds(tx)
		if err != nil {
			return err
		}
		busy := d.Job.ID != ""
		for _, g := range grants {
			svc, ok := services[g.ID]
			if !ok || g.Job != "" {
				continue
			}
			old := g.State
			w := wallets[g.Account]
			if !svc.Disabled && lowMeteredBalance(g.Rate, w) {
				for id := range g.Entries {
					persist.Notify(tx, "priority", id)
				}
			}
			stop := store.MeteredClosed || g.Stop || g.Due > 0 || !w.enabled || w.available(g.ID) == 0 || holds[g.Service]
			switch {
			case g.Stop && svc.Disabled:
				g.End, g.State = today, "closed"
				if g.ReserveCents > 0 {
					entries, e := meteredOrders(tx, g.ID)
					if e != nil {
						return e
					}
					if e = g.credit(g.billingDirection()).refresh(tx, w, entries, true, false); e != nil {
						return e
					}
				}
			case stop == svc.Disabled:
				g.State = "active"
				if stop {
					g.State = "paused"
				}
			default:
				g.State = "wait_stop"
				if !stop {
					g.State = "wait_start"
				}
				if !busy {
					svc.Disabled = stop
					err := g.deploy(tx, cur, svc, false)
					var conflict *meteredUnavailable
					if err == nil {
						busy = true
					} else if !errors.As(err, &conflict) {
						return err
					}
				}
			}
			dirty = dirty || old != g.State
		}
		if dirty {
			return persist.Save(tx, meteredKey, grants)
		}
		return nil
	})
	if err == nil {
		s.settledUsage = settled
	} else {
		s.settledUsage = nil
	}
	return err
}

func init() {
	register(module{App: "commerce", Routes: (*Server).meteredRoutes, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		var fullScan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				// Fast ticks read two UTC days. Revisit all older reports on
				// startup, hourly and on demand, including terminated grants.
				since := ""
				if now.Before(fullScan) {
					since = now.UTC().AddDate(0, 0, -1).Format(time.DateOnly)
				}
				if err := s.meteredScan(since); err != nil {
					log.Printf("按流量结算失败，将重试：%v", err)
				} else if since == "" {
					fullScan = now.Add(time.Hour)
				}
			}
		}
	}})
}
