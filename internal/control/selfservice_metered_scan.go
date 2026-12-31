package control

import (
	"database/sql"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Bill only the historical (entry, service, listener) tuple. A late sample
// belongs to the original immutable rate even after a port has been reused.
func selfMeterSamples(tx *sql.Tx, book selfMeterBook, first, last string) (map[string]map[string]meteredOrder, error) {
	byListener := map[string]*selfSeat{}
	samples := map[string]map[string]meteredOrder{}
	for id, seat := range book.Seats {
		samples[id] = map[string]meteredOrder{}
		for key := range seat.Entries {
			if prev := byListener[key]; prev != nil && prev.ID != seat.ID {
				return nil, problem(409, "按量入口存在重复计量归属")
			}
			byListener[key] = seat
		}
	}
	if len(byListener) == 0 {
		return samples, nil
	}
	rows, err := tx.Query(meteredUsage, first, last)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u spec.Usage
		if e := rows.Scan(&u.Day, &u.NodeID, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); e != nil {
			return nil, e
		}
		seat := byListener[u.ListenerID]
		if seat == nil || seat.Start > u.Day {
			continue
		}
		entry := seat.Entries[u.ListenerID]
		if entry.Node != u.NodeID || entry.Service != u.ServiceID {
			continue
		}
		s := samples[seat.ID][u.Day]
		s.Day = u.Day
		s.Reported++
		if u.Incomplete || math.MaxUint64-s.RX < u.RX || math.MaxUint64-s.TX < u.TX {
			s.Gap = true
		} else {
			s.RX += u.RX
			s.TX += u.TX
		}
		samples[seat.ID][u.Day] = s
	}
	return samples, rows.Err()
}

func (s *Server) selfMeterScan(now time.Time, full bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		book, e := selfBillingBook(tx)
		if e != nil || len(book.Seats) == 0 {
			return e
		}
		now = now.UTC()
		since := now.AddDate(0, 0, -1).Format(time.DateOnly)
		if full {
			since = "0001-01-01"
		}
		samples, e := selfMeterSamples(tx, book, since, now.Format(time.DateOnly))
		if e != nil {
			return e
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		ids := []string{}
		for id := range book.Seats {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		balances := map[string]*meteredWallet{}
		dirty := false
		for _, id := range ids {
			seat := book.Seats[id]
			if seat.WaivedAt != 0 || seat.ClosedAt != 0 && seat.ReserveCents == 0 && seat.Due == 0 && len(samples[id]) == 0 {
				continue
			}
			if balances[seat.Account] == nil {
				if balances[seat.Account], e = meteredBalance(tx, seat.Account); e != nil {
					return e
				}
			}
			g := meteredGrant{ID: id, Account: seat.Account, Name: seat.Name, Rate: seat.Rate, Due: seat.Due, ReserveCents: seat.ReserveCents}
			if seat.ClosedAt != 0 {
				g.End = now.Format(time.DateOnly)
			}
			if e = g.settleDirection(tx, samples[id], balances[seat.Account], seat.Direction); e != nil {
				return e
			}
			if seat.Due != g.Due {
				seat.Due = g.Due
				dirty = true
			}
			for _, day := range samples[id] {
				if day.Gap && !seat.Gap {
					seat.Gap = true
					dirty = true
				}
			}
		}
		if d.Job.ID != "" {
			if dirty {
				return persist.Save(tx, selfMeterKey, book)
			}
			return nil
		}
		services := map[string][]int{}
		for i, v := range cur.Catalog.Services {
			if v.Self != nil && book.Seats[v.Self.Source] != nil {
				services[v.Self.Source] = append(services[v.Self.Source], i)
			}
		}
		store, e := loadStorefront(tx)
		if e != nil {
			return e
		}
		busy := false
		for _, id := range ids {
			seat := book.Seats[id]
			if seat.ClosedAt != 0 {
				continue
			}
			items := services[id]
			wallet := balances[seat.Account]
			oldState := seat.State
			if len(items) == 0 {
				if seat.Started && seat.LastRule == 0 {
					seat.LastRule = now.Unix()
					dirty = true
				}
				if seat.Started {
					seat.State = "settling"
				}
				expired := !seat.Started && seat.HeldUntil <= now.Unix()
				drained := seat.Started && now.Unix()-seat.LastRule >= 120
				if (expired || drained) && seat.Due == 0 && (!seat.Gap || seat.ReserveCents > 0) {
					rec, e := selfLoad(tx, seat.Account)
					if e != nil {
						return e
					}
					if e = selfCloseSeat(tx, seat, &rec, now.Unix()); e != nil {
						return e
					}
					rec.Version++
					if e = persist.Save(tx, "selfservice/"+seat.Account, rec); e != nil {
						return e
					}
					dirty = true
				}
				dirty = dirty || oldState != seat.State
				continue
			}
			if !seat.Started || seat.LastRule != 0 {
				seat.Started = true
				seat.HeldUntil = 0
				seat.LastRule = 0
				dirty = true
			}
			if lowMeteredBalance(seat.Rate, wallet) {
				for _, entry := range seat.Entries {
					persist.Notify(tx, "priority", entry.Node)
				}
			}
			stop := store.MeteredClosed || seat.Due > 0 || wallet == nil || wallet.available(seat.ID) == 0 || !wallet.enabled || seat.Gap
			next := cur.Catalog
			next.Services = slices.Clone(cur.Catalog.Services)
			rec, e := selfLoad(tx, seat.Account)
			if e != nil {
				return e
			}
			src := rec.Sources[id]
			changed := false
			for _, idx := range items {
				v := cur.Catalog.Services[idx]
				if !rec.owns(seat.Account, v) {
					return problem(409, "按量归属需要管理员核实")
				}
				if slices.Contains(v.Self.Stops, "balance") == stop {
					continue
				}
				if !stop && (!src.usable(cur.Catalog) || !selfRuleAllowed(cur.Catalog, src.Grant, v)) {
					continue
				}
				selfPause(&next.Services[idx], "balance", stop)
				changed = true
			}
			seat.State = "active"
			if stop {
				seat.State = "paused"
			}
			if changed {
				seat.State = "wait_start"
				if stop {
					seat.State = "wait_stop"
				}
				if !busy && !reflect.DeepEqual(next.Services, cur.Catalog.Services) {
					// Accounting must commit even when a node is offline or
					// another pause still bars the candidate deployment.
					if _, e = tx.Exec("SAVEPOINT commerce_item"); e != nil {
						return e
					}
					var deploy error
					if !stop {
						deploy = refreshSelfRelayTargets(tx, &next, func(v spec.Service) bool {
							return rec.owns(seat.Account, v) && selfSourceID(v) == id
						})
					}
					if deploy == nil {
						_, deploy = selfDeploy(tx, "selfservice:admin:"+seat.Account, selfCommand{Account: seat.Account, Action: "billing"}, cur, rec, next, "", true)
					}
					if deploy != nil {
						if _, e = tx.Exec("ROLLBACK TO SAVEPOINT commerce_item"); e != nil {
							return e
						}
					} else {
						busy = true
					}
					if _, e = tx.Exec("RELEASE SAVEPOINT commerce_item"); e != nil {
						return e
					}
				}
			}
			dirty = dirty || oldState != seat.State
		}
		if dirty {
			return persist.Save(tx, selfMeterKey, book)
		}
		return nil
	})
}
